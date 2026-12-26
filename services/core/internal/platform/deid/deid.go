// Package deid de-identifies records for the training-data export (beta D5; terms of service §9.6, privacy policy
// draft §6.3: "with personal information removed"). It does two things:
//
//   - Pseudonym: a keyed HMAC-SHA-256 of an id under the export pepper (OWLETLY_TRAINING_EXPORT_PEPPER, never the PII
//     pepper, so an export's pseudonyms cannot be joined with shield's or crm's phone hashes), truncated to 16 bytes
//     and namespaced by kind, so the same conversation is the same pseudonym within and across exports made with one
//     pepper and nothing else can be derived from it.
//   - Text: replaces what identifies a person in free text: e-mail addresses, links, phone-like digit runs (ASCII or
//     Bangla digits, with spaces, dashes or dots between them), long letter-and-digit codes (payment transaction ids,
//     tracking numbers) and the record's own known identifiers (the customer's name words, phone and address as the
//     record holds them), each by a placeholder.
//
// Text is a best effort over content that is first-party and consented already (the merchant's sandbox chats, its own
// product copy); the export is ops-only and audited (ops.training.exported).
package deid

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Version is the de-identification rule set's version (the export manifest's versions.deid). Bump it whenever Text or
// Pseudonym changes what they produce.
const Version = 1

// Placeholders Text writes.
const (
	Email   = "<email>"
	URL     = "<url>"
	Phone   = "<phone>"
	Code    = "<code>"
	Name    = "<name>"
	Address = "<address>"
)

// Pseudonym is the export pseudonym of id in namespace kind ("ws", "conv", "msg", ...): hex of the first 16 bytes of
// HMAC-SHA-256(pepper, kind ":" id).
func Pseudonym(pepper, kind, id string) string {
	m := hmac.New(sha256.New, []byte(pepper))
	m.Write([]byte(kind + ":" + id))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// Fingerprint identifies a pepper in a manifest without revealing it (the same pepper gives the same fingerprint).
func Fingerprint(pepper string) string { return Pseudonym(pepper, "pepper", "fingerprint")[:12] }

var (
	emailRe = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	urlRe   = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>"']+`)
	// a run of digits (ASCII or Bangla) with optional separators, possibly starting with +; judged by its digit count
	digitRunRe = regexp.MustCompile(`\+?[0-9০-৯](?:[0-9০-৯]|[ .\-‐–](?:[0-9০-৯]))*`)
	// a token of 8+ letters and digits holding both (a bKash TrxID such as 9C7A1B2D3E, a tracking number)
	codeRe = regexp.MustCompile(`\b[A-Za-z0-9]{8,}\b`)
)

// phoneDigits is how many digits make a run phone-like: a Bangladeshi mobile number has 11 (10 without the 0), a
// landline 7 to 9; prices, quantities and sizes stay below.
const phoneDigits = 7

// Text returns s with e-mails, links, phone-like digit runs, letter-and-digit codes and every known identifier replaced
// by placeholders. known holds the record's own identifiers: a full name is replaced as a whole and word by word (words
// of two runes or more), phones and addresses as written (case-insensitively).
func Text(s string, known ...string) string {
	if s == "" {
		return s
	}
	s = emailRe.ReplaceAllString(s, Email)
	s = urlRe.ReplaceAllString(s, URL)
	s = replaceKnown(s, known)
	s = digitRunRe.ReplaceAllStringFunc(s, func(run string) string {
		n := 0
		for _, r := range run {
			if unicode.IsDigit(r) {
				n++
			}
		}
		if n >= phoneDigits {
			return Phone
		}
		return run
	})
	s = codeRe.ReplaceAllStringFunc(s, func(tok string) string {
		letters, digits := false, false
		for _, r := range tok {
			switch {
			case r >= '0' && r <= '9':
				digits = true
			default:
				letters = true
			}
		}
		if letters && digits {
			return Code
		}
		return tok
	})
	return s
}

// replaceKnown replaces the record's own identifiers, longest first so a full address goes before a word of it.
func replaceKnown(s string, known []string) string {
	type term struct {
		text, with string
		word       bool
	}
	var terms []term
	for _, k := range known {
		k = strings.TrimSpace(k)
		if utf8.RuneCountInString(k) < 2 {
			continue
		}
		with := Name
		switch {
		case looksLikePhone(k):
			with = Phone
		case strings.ContainsAny(k, ",0123456789০১২৩৪৫৬৭৮৯") || utf8.RuneCountInString(k) > 40:
			with = Address
		}
		terms = append(terms, term{text: k, with: with, word: with == Name})
		if with == Name {
			for _, w := range strings.Fields(k) {
				if utf8.RuneCountInString(w) >= 2 {
					terms = append(terms, term{text: w, with: Name, word: true})
				}
			}
		}
	}
	sort.SliceStable(terms, func(i, j int) bool {
		return utf8.RuneCountInString(terms[i].text) > utf8.RuneCountInString(terms[j].text)
	})
	for _, t := range terms {
		q := regexp.QuoteMeta(t.text)
		if t.word {
			// a whole word: not inside another word (Bengali letters count as word characters here)
			q = `(^|[^\p{L}\p{M}\p{N}])` + q + `($|[^\p{L}\p{M}\p{N}])`
			re := regexp.MustCompile(`(?i)` + q)
			// two passes: adjacent occurrences share the separator between them
			for i := 0; i < 2; i++ {
				s = re.ReplaceAllString(s, "${1}"+t.with+"${2}")
			}
			continue
		}
		s = regexp.MustCompile(`(?i)`+q).ReplaceAllString(s, t.with)
	}
	return s
}

func looksLikePhone(s string) bool {
	n := 0
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			n++
		case r == '+' || r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return false
		}
	}
	return n >= phoneDigits
}
