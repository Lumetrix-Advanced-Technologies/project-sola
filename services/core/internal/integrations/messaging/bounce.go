package messaging

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
)

// Bounce kinds.
const (
	BounceHard      = "hard"      // the address does not exist / cannot receive: suppress it
	BounceSoft      = "soft"      // mailbox full, temporary failure, delayed: record only
	BouncePolicy    = "policy"    // refused by the receiver's policy (spam filter, reputation, 5.7.x): record, alert
	BounceComplaint = "complaint" // the recipient reported the message as spam (ARF feedback report): suppress
)

// BounceReport is one recipient's outcome taken from a delivery status notification (RFC 3464) or a complaint
// feedback report (RFC 5965).
type BounceReport struct {
	Kind       string // hard | soft | policy | complaint
	Recipient  string // the address that bounced (lower case)
	Status     string // the enhanced status code, e.g. "5.1.1"
	Action     string // failed | delayed | delivered | relayed | expanded | abuse (complaints)
	Diagnostic string // the remote server's text (trimmed, at most 300 bytes)
	// MessageRef is Owletly's message id when the report can be tied to one: from the VERP envelope address
	// (bounces+<ref>@domain) the report was sent to, else from the original Message-ID (<ref>@domain).
	MessageRef string
}

// ErrNotAReport is returned for a message that is neither a DSN nor an ARF report (an auto-reply, spam): the caller
// deletes it from the bounce mailbox without action.
var ErrNotAReport = errors.New("messaging: not a delivery status or feedback report")

var verpRe = regexp.MustCompile(`(?i)\bbounces\+([0-9a-f-]{36})@`)

// refFromMessageID extracts an Owletly message id from "<uuid@domain>" (the notify module sets Message-IDs so).
var msgIDRe = regexp.MustCompile(`(?i)<?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})@`)

// ParseBounce reads one raw message from the bounce mailbox and returns its per-recipient reports.
func ParseBounce(raw []byte) ([]BounceReport, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrNotAReport
	}
	ref := ""
	for _, h := range []string{"To", "Delivered-To", "X-Original-To", "Envelope-To"} {
		if m := verpRe.FindStringSubmatch(msg.Header.Get(h)); m != nil {
			ref = strings.ToLower(m[1])
			break
		}
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mt, "multipart/report") || params["boundary"] == "" {
		return nil, ErrNotAReport
	}
	reportType := strings.ToLower(params["report-type"])
	if reportType != "delivery-status" && reportType != "feedback-report" {
		return nil, ErrNotAReport
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var reports []BounceReport
	var feedback textproto.MIMEHeader
	origRecipient := ""
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(reports) > 0 || feedback != nil {
				break // a truncated tail after the useful parts
			}
			return nil, ErrNotAReport
		}
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		body, _ := io.ReadAll(io.LimitReader(p, 256<<10))
		switch strings.ToLower(ct) {
		case "message/delivery-status", "message/global-delivery-status":
			reports = append(reports, parseDeliveryStatus(body)...)
		case "message/feedback-report":
			feedback = readHeaderBlock(body)
		case "text/rfc822-headers", "message/rfc822", "message/rfc822-headers", "message/global-headers":
			hdr := readHeaderBlock(body)
			if ref == "" {
				if m := msgIDRe.FindStringSubmatch(hdr.Get("Message-Id")); m != nil {
					ref = strings.ToLower(m[1])
				}
			}
			if a, err := mail.ParseAddress(hdr.Get("To")); err == nil {
				origRecipient = strings.ToLower(a.Address)
			}
		}
	}
	if feedback != nil {
		rcpt := addrOf(feedback.Get("Original-Rcpt-To"))
		if rcpt == "" {
			rcpt = origRecipient
		}
		if rcpt == "" {
			return nil, ErrNotAReport
		}
		return []BounceReport{{Kind: BounceComplaint, Recipient: rcpt, Action: "abuse",
			Diagnostic: clip(feedback.Get("Feedback-Type"), 300), MessageRef: ref}}, nil
	}
	if len(reports) == 0 {
		return nil, ErrNotAReport
	}
	for i := range reports {
		reports[i].MessageRef = ref
		if reports[i].Recipient == "" {
			reports[i].Recipient = origRecipient
		}
	}
	return reports, nil
}

// parseDeliveryStatus reads the per-message block and the per-recipient blocks of a message/delivery-status part.
func parseDeliveryStatus(body []byte) []BounceReport {
	blocks := splitBlocks(body)
	var out []BounceReport
	for i, b := range blocks {
		if i == 0 && b.Get("Final-Recipient") == "" && b.Get("Original-Recipient") == "" {
			continue // the per-message fields (Reporting-MTA, Arrival-Date)
		}
		rcpt := addrOf(b.Get("Final-Recipient"))
		if rcpt == "" {
			rcpt = addrOf(b.Get("Original-Recipient"))
		}
		action := strings.ToLower(strings.TrimSpace(b.Get("Action")))
		status := strings.TrimSpace(strings.Fields(b.Get("Status") + " ")[0])
		r := BounceReport{Recipient: rcpt, Action: action, Status: status, Diagnostic: clip(oneLine(b.Get("Diagnostic-Code")), 300)}
		r.Kind = classifyBounce(action, status)
		if r.Kind == "" {
			continue // delivered, relayed, expanded: nothing to do
		}
		out = append(out, r)
	}
	return out
}

// classifyBounce maps an Action and a Status to a kind ("" for a successful delivery notice).
func classifyBounce(action, status string) string {
	switch action {
	case "delivered", "relayed", "expanded":
		return ""
	case "delayed":
		return BounceSoft
	}
	switch {
	case strings.HasPrefix(status, "5.7."):
		return BouncePolicy
	case status == "5.2.2" || status == "5.2.3": // mailbox full, message too large: the address exists
		return BounceSoft
	case strings.HasPrefix(status, "5."):
		return BounceHard
	case strings.HasPrefix(status, "4."):
		return BounceSoft
	case action == "failed":
		return BounceHard
	}
	return BounceSoft
}

// splitBlocks parses blank-line separated header blocks.
func splitBlocks(body []byte) []textproto.MIMEHeader {
	var out []textproto.MIMEHeader
	norm := bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	for _, chunk := range bytes.Split(norm, []byte("\n\n")) {
		if len(bytes.TrimSpace(chunk)) == 0 {
			continue
		}
		h := readHeaderBlock(chunk)
		if len(h) > 0 {
			out = append(out, h)
		}
	}
	return out
}

func readHeaderBlock(b []byte) textproto.MIMEHeader {
	norm := bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	norm = bytes.TrimLeft(norm, "\n")
	if i := bytes.Index(norm, []byte("\n\n")); i >= 0 {
		norm = norm[:i+1]
	}
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(append(bytes.TrimRight(norm, "\n"), '\n', '\n'))))
	h, err := r.ReadMIMEHeader()
	if err != nil && len(h) == 0 {
		return textproto.MIMEHeader{}
	}
	return h
}

// addrOf takes "rfc822; user@example.com" (or a bare address) and returns the lower-cased address.
func addrOf(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ';'); i >= 0 {
		v = strings.TrimSpace(v[i+1:])
	}
	v = strings.Trim(v, "<>")
	if !strings.Contains(v, "@") {
		return ""
	}
	return strings.ToLower(v)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
