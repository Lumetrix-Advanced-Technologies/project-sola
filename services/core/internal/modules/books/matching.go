package books

import (
	"strings"
	"unicode"

	"github.com/google/uuid"
)

// --- aged buckets --------------------------------------------------------------------------------------------

// AgeBucket names the aged-receivables bucket of an item `days` past due (≤ 0 = current).
func AgeBucket(days int) string {
	switch {
	case days <= 0:
		return "current"
	case days <= 30:
		return "1_30"
	case days <= 60:
		return "31_60"
	case days <= 90:
		return "61_90"
	default:
		return "90_plus"
	}
}

// AgeBuckets in display order.
var AgeBuckets = []string{"current", "1_30", "31_60", "61_90", "90_plus"}

// --- bank matching -------------------------------------------------------------------------------------------

// MatchCandidate is a ledger line that may match a statement line.
type MatchCandidate struct {
	JournalLineID uuid.UUID  `json:"journal_line_id"`
	EntryID       uuid.UUID  `json:"entry_id"`
	EntryNumber   string     `json:"entry_number"`
	Date          Date       `json:"date"`
	AmountMinor   int64      `json:"amount_minor"` // signed: + money in (debit on the bank account)
	Ref           string     `json:"ref"`
	Memo          string     `json:"memo"`
	PartnerName   string     `json:"partner_name"`
	PaymentID     *uuid.UUID `json:"payment_id,omitempty"`
	// StatementRef is the payment's statement reference (a counter payment's bKash TrxID or card approval code, B5).
	StatementRef string   `json:"statement_ref,omitempty"`
	Score        int      `json:"score"`
	Reasons      []string `json:"reasons"`
}

// ScoreMatch scores how well a ledger candidate matches a statement line (0–100). Amount equality (within
// tolerance) is required; reference and partner hits and date proximity add confidence. A payment's statement
// reference (the TrxID or approval code recorded at the counter, B5) named as a whole word of the line's reference or
// description is the strongest hit ("statement_ref", +35): it tells two equal counter receipts of a day apart, which
// amount and date cannot (§3.10).
func ScoreMatch(lineAmount int64, lineDate Date, lineRef, lineText, linePartner string, c *MatchCandidate, windowDays int, tolerance int64) bool {
	diff := lineAmount - c.AmountMinor
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance || (lineAmount > 0) != (c.AmountMinor > 0) {
		return false
	}
	days := lineDate.DaysUntil(c.Date)
	if days < 0 {
		days = -days
	}
	if days > windowDays {
		return false
	}
	score := 50
	c.Reasons = []string{"amount"}
	if diff == 0 {
		score += 5
	}
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	ref := norm(c.Ref)
	hay := norm(lineRef + " " + lineText)
	if sr := alnum(c.StatementRef); len(sr) >= 4 && hasWord(lineRef+" "+lineText, sr) {
		score += 35
		c.Reasons = append(c.Reasons, "statement_ref")
	} else if ref != "" && len(ref) >= 4 && strings.Contains(hay, ref) {
		score += 30
		c.Reasons = append(c.Reasons, "reference")
	} else if nr := norm(lineRef); nr != "" && len(nr) >= 4 && strings.Contains(norm(c.Ref+" "+c.Memo+" "+c.EntryNumber), nr) {
		score += 25
		c.Reasons = append(c.Reasons, "reference")
	}
	if p := norm(c.PartnerName); p != "" && len(p) >= 3 && (strings.Contains(norm(linePartner+" "+lineText), p)) {
		score += 5
		c.Reasons = append(c.Reasons, "partner")
	}
	if windowDays > 0 {
		score += 10 * (windowDays - days) / windowDays
	} else {
		score += 10
	}
	if days == 0 {
		c.Reasons = append(c.Reasons, "same_day")
	}
	if score > 100 {
		score = 100
	}
	c.Score = score
	return true
}

// alnum is s in lower case with everything but letters and digits dropped ("APPR-77" → "appr77").
func alnum(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// hasWord reports whether ref (in alnum form) is a whole word of s: s is split at spaces and at the punctuation
// statements put around a reference (: ; , / | # = ( ) [ ]), each word is cut again at the joiners - . _ (except between
// two digits, so an amount "4821.00", a date "2026-12-25" or a phone number "01711-482913" stays whole), and a run of
// those parts is compared in alnum form. "TrxID:9KJ2M4X7Q1", "TrxID-9KJ2M4X7Q1", "TrxID.9KJ2M4X7Q1" and "APPR-77" are
// hits. A TrxID inside a longer id ("TRX9KJ2M4X7Q1") is not, nor is an approval code inside a longer number: a counter
// reference is short, and a part of another transaction's id must not match it.
func hasWord(s, ref string) bool {
	if ref == "" {
		return false
	}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(":;,/|#=()[]", r) }) {
		parts := joinedParts(f)
		for i := range parts {
			w := ""
			for _, p := range parts[i:] {
				if w += alnum(p); w == ref {
					return true
				} else if len(w) >= len(ref) {
					break
				}
			}
		}
	}
	return false
}

// joinedParts cuts a word at - . _ where they do not stand between two digits ("TrxID-9KJ2" → TrxID, 9KJ2; "4821.00"
// stays whole).
func joinedParts(w string) []string {
	rs := []rune(w)
	var parts []string
	from := 0
	for i, r := range rs {
		if !strings.ContainsRune("-._", r) || (i > 0 && i < len(rs)-1 && unicode.IsDigit(rs[i-1]) && unicode.IsDigit(rs[i+1])) {
			continue
		}
		parts = append(parts, string(rs[from:i]))
		from = i + 1
	}
	return append(parts, string(rs[from:]))
}

// orDate returns d, or def when d is unset.
func orDate(d, def Date) Date {
	if d.IsZero() {
		return def
	}
	return d
}

// max of two dates.
func maxDate(a, b Date) Date {
	if a.After(b) {
		return a
	}
	return b
}
