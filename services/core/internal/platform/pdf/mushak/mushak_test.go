package mushak

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/pdf"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// sample is an Owletly subscription invoice as billing hands it over (D-1675: Lumetrix issues, a collection agent line).
func sample(lang string) Document {
	dhaka := time.FixedZone("Asia/Dhaka", 6*3600)
	return Document{
		Lang: lang, Title: "Tax Invoice", TitleLocal: "কর চালানপত্র", Form: "Mushak-6.3",
		Serial: "OWL-BD-2026-000007", IssuedAt: time.Date(2026, 12, 23, 4, 30, 0, 0, time.UTC), Location: dhaka, Currency: "BDT",
		Seller: Party{Name: "Lumetrix Pty Ltd", Address: "Level 2, 11 Example Street, Sydney NSW 2000, Australia", BIN: "",
			Extra: []string{"Lumetrix · Owletly team", "ABN 00 000 000 000", "billing@example.test",
				"Collected on behalf of the seller by Example Collections Ltd, BIN 000000000-0000 — House 1, Road 2, Dhaka 1212"}},
		Buyer: Party{Name: "ঢাকা থ্রেডস লিমিটেড", Address: "বাড়ি ১২, সড়ক ৫, ধানমন্ডি, ঢাকা ১২০৯", BIN: "001234567-0101"},
		Lines: []Line{
			{Description: "Owletly suite: Growth (21 Nov 2026 – 21 Dec 2026)", ServiceCode: "S099.10", Unit: "service", Quantity: "1",
				UnitPriceMinor: 433_913, ValueMinor: 433_913, VATRateBps: 1500, VATMinor: 65_087, TotalMinor: 499_000},
			{Description: "ওলেটলি শিল্ড: অতিরিক্ত আসন × ৩ (ডিসেম্বর ২০২৬)", ServiceCode: "S099.10", Unit: "seat", Quantity: "3",
				UnitPriceMinor: 86_957, ValueMinor: 260_870, VATRateBps: 1500, VATMinor: 39_130, TotalMinor: 300_000},
		},
		NetMinor: 694_783, VATMinor: 104_217, TotalMinor: 799_000, WithheldMinor: 104_217,
		Notes: []string{"Prices are tax-inclusive: VAT 15% is carved out of the price.",
			"VAT deducted at source by the buyer under the VAT and SD Act 2012; a Mushak-6.6 certificate is due.",
			"Rate and treatment not yet confirmed by a tax adviser."},
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if string(want) != got {
		t.Fatalf("%s differs from the golden file (run with -update after checking the layout):\n%s", name, got)
	}
}

// TestGoldenLayoutBengaliAndEnglish freezes the rendered layout (the text in reading order) of the same invoice in
// both label languages. The Bengali form must carry the NBR captions, the English one their translations; both carry
// the serial, the parties with their BINs, the service code, the rate and the amounts.
func TestGoldenLayoutBengaliAndEnglish(t *testing.T) {
	for _, lang := range Langs {
		t.Run(lang, func(t *testing.T) {
			b, err := Render(sample(lang))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(bytes.TrimSpace(b), []byte("%%EOF")) {
				t.Fatalf("not a PDF: %q…", b[:16])
			}
			if dir := os.Getenv("OWLETLY_PDF_DUMP"); dir != "" { // a copy to look at (pdftoppm) when the layout changes
				_ = os.WriteFile(filepath.Join(dir, "mushak63_"+lang+".pdf"), b, 0o644)
			}
			text, err := pdf.ExtractText(b)
			if err != nil {
				t.Fatal(err)
			}
			must := []string{"OWL-BD-2026-000007", "001234567-0101", "S099.10", "15%", "4,339.13", "7,990.00", "ঢাকা থ্রেডস লিমিটেড", "23/12/2026", "10:30"}
			if lang == LangBengali {
				must = append(must, "কর চালানপত্র", "মূসক-৬.৩", "নিবন্ধিত ব্যক্তির বিআইএন", "ক্রেতার নাম", "উৎসে কর্তিত মূসক", "সর্বমোট")
			} else {
				must = append(must, "Tax Invoice", "Mushak-6.3", "BIN of the registered person", "Buyer's name", "VAT deducted at source", "Total")
			}
			for _, m := range must {
				if !strings.Contains(text, m) {
					t.Errorf("%s: %q missing from\n%s", lang, m, text)
				}
			}
			golden(t, "mushak63_"+lang+".txt", text)
		})
	}
}

// TestPlainInvoiceHasNoFormReference: an unregistered issuer's document is an "Invoice" without the government header
// or the Mushak reference (an unregistered business must not issue a Mushak-6.3; tax.md §5).
func TestPlainInvoiceHasNoFormReference(t *testing.T) {
	d := sample(LangEnglish)
	d.Title, d.TitleLocal, d.Form = "Invoice", "", ""
	d.Notes = nil // the sample's notes name the Mushak-6.6 certificate
	d.Lines[0].VATRateBps, d.Lines[0].VATMinor, d.VATMinor, d.WithheldMinor = 0, 0, 0, 0
	b, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := pdf.ExtractText(b)
	for _, no := range []string{"Mushak", "National Board of Revenue", "deducted at source"} {
		if strings.Contains(text, no) {
			t.Fatalf("plain invoice prints %q:\n%s", no, text)
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(text), "Invoice") {
		t.Fatalf("title:\n%s", text)
	}
}

// TestSizeStaysUnderTheStorageCap: a typical document is a few tens of kilobytes (subset fonts), and a long one (120
// lines over several pages, every column wrapped) stays far under the 2 MiB the billing store accepts.
func TestSizeStaysUnderTheStorageCap(t *testing.T) {
	b, err := Render(sample(LangBengali))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 160<<10 {
		t.Fatalf("a two-line Bengali invoice is %d bytes; the fonts are not being subset", len(b))
	}
	long := sample(LangBengali)
	long.Lines = nil
	for i := 0; i < 120; i++ {
		ln := sample(LangBengali).Lines[i%2]
		ln.Description = strings.Repeat(ln.Description+" ", 3)
		long.Lines = append(long.Lines, ln)
	}
	b, err = Render(long)
	if err != nil {
		t.Fatal(err)
	}
	text, err := pdf.ExtractText(b)
	if err != nil {
		t.Fatal(err)
	}
	pages := strings.Count(text, "\f") + 1
	if pages < 3 || !strings.Contains(text, "1/"+itoa(pages)) || !strings.Contains(text, itoa(pages)+"/"+itoa(pages)) {
		t.Fatalf("%d pages, footers:\n%s", pages, text[len(text)-200:])
	}
	if len(b) > 1<<20 {
		t.Fatalf("a 120-line document is %d bytes", len(b))
	}
	// every page of a long table repeats the column captions
	if n := strings.Count(text, captions[LangBengali].sl); n != pages {
		t.Fatalf("table header on %d of %d pages", n, pages)
	}
}

func TestRejectsUnknownLanguage(t *testing.T) {
	if _, err := Render(Document{Lang: "fr"}); err == nil {
		t.Fatal("rendered with an unsupported language")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
