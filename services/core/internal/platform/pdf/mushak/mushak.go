// Package mushak renders a Bangladesh VAT tax invoice laid out to the National Board of Revenue's form Mushak-6.3
// (VAT and SD Rules 2016, rule 40(1)(c) and (f)): the government header, the registered person's name, BIN and
// address of issue, the buyer's name, BIN and address, the serial number with the date and time of issue, the
// goods-or-services table (description with the service code, unit, quantity, unit price, value, supplementary duty
// rate and amount, VAT rate and amount, value including all duties and taxes), the totals and the signature line of
// the responsible person. The same renderer prints a plain "Invoice" when the issuer is not registered (no form
// reference) and serves both Owletly's own subscription invoices (billing) and a merchant's books invoices behind the
// Bangladesh pack. Labels are Bangla or English (Lang); amounts keep Western digits either way.
//
// The service code, the rate and the treatment printed are whatever the caller's tax snapshot says: this package
// never decides tax, and whether an adviser verified a value stays with that value (kb/runbooks/tax.md §10).
package mushak

import (
	"fmt"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/pdf"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Languages of the labels.
const (
	LangBengali = "bn"
	LangEnglish = "en"
)

// Langs lists the languages a document is rendered in.
var Langs = []string{LangBengali, LangEnglish}

// ValidLang reports whether lang is a supported label language.
func ValidLang(lang string) bool { return lang == LangBengali || lang == LangEnglish }

// Party is the seller or the buyer as printed.
type Party struct {
	Name    string
	Address string
	// BIN is the party's registration under the regime's label (the Business Identification Number).
	BIN string
	// Extra lines printed under the party (the public trading line, an ABN, an email, a collection agent's line).
	Extra []string
}

// Line is one row of the table. Amounts are minor units of Document.Currency; rates are basis points.
type Line struct {
	Description    string
	ServiceCode    string
	Unit           string
	Quantity       string
	UnitPriceMinor int64
	// ValueMinor is the line's value excluding VAT (and SD); TotalMinor is the value including all duties and taxes.
	ValueMinor int64
	SDRateBps  int
	SDMinor    int64
	VATRateBps int
	VATMinor   int64
	TotalMinor int64
}

// Document is everything the form prints.
type Document struct {
	Lang string
	// Title is the English title ("Tax Invoice", "Invoice"); TitleLocal the Bangla one ("কর চালানপত্র"); Form the form
	// reference ("Mushak-6.3") or "" for a plain invoice.
	Title      string
	TitleLocal string
	Form       string
	Serial     string
	IssuedAt   time.Time
	Location   *time.Location
	Currency   string
	Seller     Party
	Buyer      Party
	// Destination is the place of supply printed on the form ("" = the buyer's address).
	Destination string
	Lines       []Line
	NetMinor    int64
	SDMinor     int64
	VATMinor    int64
	TotalMinor  int64
	// WithheldMinor is VAT the buyer deducts at source (VDS); when set the amount payable is printed as well.
	WithheldMinor int64
	// Notes are printed under the totals (the regime footer, payment state, the adviser-verification line).
	Notes []string
	// Signatory is the responsible person's name and designation; empty leaves the line blank for a wet signature.
	Signatory string
}

// labels are the form's captions in one language.
type labels struct {
	government, board, ruleRef                                         string
	seller, sellerBIN, sellerAddress                                   string
	buyer, buyerBIN, buyerAddress, destination, vehicle, notApplicable string
	serial, issueDate, issueTime                                       string
	sl, description, serviceCode, unit, quantity, unitPrice, value     string
	sdRate, sdAmount, vatRate, vatAmount, totalIncl                    string
	total, withheld, payable, signature, page                          string
}

var captions = map[string]labels{
	LangBengali: {
		government: "গণপ্রজাতন্ত্রী বাংলাদেশ সরকার", board: "জাতীয় রাজস্ব বোর্ড",
		ruleRef: "[বিধি ৪০ এর উপ-বিধি (১) এর দফা (গ) ও দফা (চ) দ্রষ্টব্য]",
		seller:  "নিবন্ধিত ব্যক্তির নাম", sellerBIN: "নিবন্ধিত ব্যক্তির বিআইএন", sellerAddress: "চালানপত্র ইস্যুর ঠিকানা",
		buyer: "ক্রেতার নাম", buyerBIN: "ক্রেতার বিআইএন", buyerAddress: "ক্রেতার ঠিকানা", destination: "সরবরাহের গন্তব্যস্থল",
		vehicle: "যানবাহনের প্রকৃতি ও নম্বর", notApplicable: "প্রযোজ্য নয়",
		serial: "চালানপত্র নম্বর", issueDate: "ইস্যুর তারিখ", issueTime: "ইস্যুর সময়",
		sl: "ক্রমিক", description: "পণ্য বা সেবার বর্ণনা", serviceCode: "সেবা কোড", unit: "একক", quantity: "পরিমাণ",
		unitPrice: "একক মূল্য", value: "মোট মূল্য", sdRate: "সম্পূরক শুল্কের হার", sdAmount: "সম্পূরক শুল্ক",
		vatRate: "মূসকের হার", vatAmount: "মূসকের পরিমাণ", totalIncl: "সকল শুল্ক ও করসহ মূল্য",
		total: "সর্বমোট", withheld: "উৎসে কর্তিত মূসক", payable: "পরিশোধযোগ্য",
		signature: "প্রতিষ্ঠান কর্তৃপক্ষের দায়িত্বপ্রাপ্ত ব্যক্তির নাম, পদবি ও স্বাক্ষর", page: "পৃষ্ঠা",
	},
	LangEnglish: {
		government: "Government of the People's Republic of Bangladesh", board: "National Board of Revenue",
		ruleRef: "[See clause (c) and clause (f) of sub-rule (1) of rule 40]",
		seller:  "Name of the registered person", sellerBIN: "BIN of the registered person", sellerAddress: "Address of invoice issue",
		buyer: "Buyer's name", buyerBIN: "Buyer's BIN", buyerAddress: "Buyer's address", destination: "Destination of supply",
		vehicle: "Vehicle type and number", notApplicable: "Not applicable",
		serial: "Invoice number", issueDate: "Date of issue", issueTime: "Time of issue",
		sl: "Sl.", description: "Description of goods or service", serviceCode: "Service code", unit: "Unit", quantity: "Quantity",
		unitPrice: "Unit price", value: "Total value", sdRate: "SD rate", sdAmount: "SD amount",
		vatRate: "VAT rate", vatAmount: "VAT amount", totalIncl: "Value incl. all duties and taxes",
		total: "Total", withheld: "VAT deducted at source", payable: "Amount payable",
		signature: "Name, designation and signature of the person responsible", page: "Page",
	},
}

// Layout constants (points).
const (
	margin  = 36.0
	bodyPt  = 7.0
	labelPt = 7.5
	rowPad  = 2.5
	hair    = 0.4
	rule    = 0.8
)

// Table columns in order; widths sum to the content width (A4 − 2 × margin = 523.28).
var columns = []struct {
	key   string
	width float64
	right bool
}{
	{"sl", 26, false}, {"description", 92.28, false}, {"service", 34, false}, {"unit", 30, false}, {"quantity", 36, true},
	{"unitPrice", 50, true}, {"value", 54, true}, {"sdRate", 30, true}, {"sd", 36, true}, {"vatRate", 32, true},
	{"vat", 46, true}, {"total", 57, true},
}

// Render draws the document as a PDF.
func Render(d Document) ([]byte, error) {
	if !ValidLang(d.Lang) {
		return nil, fmt.Errorf("mushak: unsupported language %q", d.Lang)
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	l := captions[d.Lang]
	title := d.Title
	if d.Lang == LangBengali && d.TitleLocal != "" {
		title = d.TitleLocal
	}
	doc := pdf.New(strings.TrimSpace(title+" "+d.Serial), d.IssuedAt)
	doc.AddPage()
	r := &renderer{doc: doc, d: d, l: l, title: title}
	w, h := doc.PageSize()
	r.width, r.bottom = w-2*margin, h-margin-24
	if err := r.header(); err != nil {
		return nil, err
	}
	if err := r.parties(); err != nil {
		return nil, err
	}
	if err := r.table(); err != nil {
		return nil, err
	}
	if err := r.totals(); err != nil {
		return nil, err
	}
	if err := r.notes(); err != nil {
		return nil, err
	}
	if err := r.signature(); err != nil {
		return nil, err
	}
	if err := r.footers(); err != nil {
		return nil, err
	}
	return doc.Bytes()
}

type renderer struct {
	doc    *pdf.Doc
	d      Document
	l      labels
	title  string
	y      float64 // the next free baseline
	width  float64
	bottom float64 // the last usable y of a page
}

func (r *renderer) amount(minor int64) string { return money.New(minor, r.d.Currency).FormatNumber() }

func (r *renderer) pct(bps int) string {
	if bps == 0 {
		return "—"
	}
	return taxpack.PercentLabel(bps)
}

// text draws s at (x, y) in st and returns its width.
func (r *renderer) text(x, y float64, st pdf.Style, s string) error {
	_, err := r.doc.Text(x, y, st, s)
	return err
}

// newPage starts a page when the next block of height h would run past the bottom.
func (r *renderer) ensure(h float64) {
	if r.y+h > r.bottom {
		r.doc.AddPage()
		r.y = margin + 8
	}
}

// header: the government lines, the title, the form reference and the serial block.
func (r *renderer) header() error {
	mid := margin + r.width/2
	r.y = margin + 10
	small := pdf.Style{Size: 8.5}
	if r.d.Form != "" {
		if err := r.doc.TextCenter(mid, r.y, small, r.l.government); err != nil {
			return err
		}
		r.y += 11
		if err := r.doc.TextCenter(mid, r.y, small, r.l.board); err != nil {
			return err
		}
		r.y += 15
	}
	if err := r.doc.TextCenter(mid, r.y, pdf.Style{Size: 13, Bold: true}, r.title); err != nil {
		return err
	}
	r.y += 11
	if r.d.Form != "" {
		sub := r.d.Form
		if r.d.Lang == LangBengali {
			sub = "মূসক-৬.৩"
		}
		if err := r.doc.TextCenter(mid, r.y, pdf.Style{Size: 8}, sub+"  "+r.l.ruleRef); err != nil {
			return err
		}
		r.y += 12
	} else if r.d.Lang == LangBengali && r.d.Title != "" {
		if err := r.doc.TextCenter(mid, r.y, pdf.Style{Size: 8}, r.d.Title); err != nil {
			return err
		}
		r.y += 12
	}
	r.y += 6
	return nil
}

// field prints "label: value" with the value wrapped in the remaining width; it returns the height used.
func (r *renderer) field(x, y, width float64, label, value string) (float64, error) {
	lw, err := r.doc.Width(pdf.Style{Size: labelPt}, label+": ")
	if err != nil {
		return 0, err
	}
	if err := r.text(x, y, pdf.Style{Size: labelPt}, label+":"); err != nil {
		return 0, err
	}
	if value == "" {
		value = "—"
	}
	lines, err := r.doc.Wrap(pdf.Style{Size: labelPt}, value, width-lw)
	if err != nil {
		return 0, err
	}
	for i, ln := range lines {
		if err := r.text(x+lw, y+float64(i)*10, pdf.Style{Size: labelPt, Bold: true}, ln); err != nil {
			return 0, err
		}
	}
	return float64(len(lines)) * 10, nil
}

// parties: the seller block (left) with the serial block (right), then the buyer block with the supply details.
func (r *renderer) parties() error {
	left, right := margin, margin+r.width*0.58
	leftW, rightW := r.width*0.56, r.width*0.42
	top := r.y
	y := top
	for _, f := range []struct{ label, value string }{{r.l.seller, r.d.Seller.Name}, {r.l.sellerBIN, r.d.Seller.BIN}, {r.l.sellerAddress, r.d.Seller.Address}} {
		h, err := r.field(left, y, leftW, f.label, f.value)
		if err != nil {
			return err
		}
		y += h
	}
	for _, ex := range r.d.Seller.Extra {
		lines, err := r.doc.Wrap(pdf.Style{Size: 7}, ex, leftW)
		if err != nil {
			return err
		}
		for _, ln := range lines {
			if err := r.text(left, y, pdf.Style{Size: 7}, ln); err != nil {
				return err
			}
			y += 9
		}
	}
	leftBottom := y
	y = top
	issued := r.d.IssuedAt.In(r.d.Location)
	for _, f := range []struct{ label, value string }{{r.l.serial, r.d.Serial}, {r.l.issueDate, issued.Format("02/01/2006")}, {r.l.issueTime, issued.Format("15:04")}} {
		h, err := r.field(right, y, rightW, f.label, f.value)
		if err != nil {
			return err
		}
		y += h
	}
	r.y = max(leftBottom, y) + 6
	r.doc.Line(margin, r.y-5, margin+r.width, r.y-5, hair)
	r.y += 6
	top = r.y
	y = top
	for _, f := range []struct{ label, value string }{{r.l.buyer, r.d.Buyer.Name}, {r.l.buyerBIN, r.d.Buyer.BIN}, {r.l.buyerAddress, r.d.Buyer.Address}} {
		h, err := r.field(left, y, leftW, f.label, f.value)
		if err != nil {
			return err
		}
		y += h
	}
	for _, ex := range r.d.Buyer.Extra {
		if err := r.text(left, y, pdf.Style{Size: 7}, ex); err != nil {
			return err
		}
		y += 9
	}
	leftBottom = y
	y = top
	dest := r.d.Destination
	if dest == "" {
		dest = r.d.Buyer.Address
	}
	for _, f := range []struct{ label, value string }{{r.l.destination, dest}, {r.l.vehicle, r.l.notApplicable}} {
		h, err := r.field(right, y, rightW, f.label, f.value)
		if err != nil {
			return err
		}
		y += h
	}
	r.y = max(leftBottom, y) + 8
	return nil
}

// columnX is the left edge of column i.
func columnX(i int) float64 {
	x := margin
	for j := 0; j < i; j++ {
		x += columns[j].width
	}
	return x
}

// tableHeader draws the column captions (wrapped) with a grey band and returns the row height.
func (r *renderer) tableHeader() error {
	st := pdf.Style{Size: 6.2, Bold: true}
	names := map[string]string{"sl": r.l.sl, "description": r.l.description, "service": r.l.serviceCode, "unit": r.l.unit, "quantity": r.l.quantity,
		"unitPrice": r.l.unitPrice, "value": r.l.value, "sdRate": r.l.sdRate, "sd": r.l.sdAmount, "vatRate": r.l.vatRate, "vat": r.l.vatAmount, "total": r.l.totalIncl}
	wrapped := make([][]string, len(columns))
	rows := 1
	for i, c := range columns {
		lines, err := r.doc.Wrap(st, names[c.key], c.width-2*rowPad)
		if err != nil {
			return err
		}
		wrapped[i] = lines
		rows = max(rows, len(lines))
	}
	h := float64(rows)*8.5 + 2*rowPad
	r.doc.FillRect(margin, r.y, r.width, h, 0.92)
	for i := range columns {
		x := columnX(i)
		for j, ln := range wrapped[i] {
			if err := r.text(x+rowPad, r.y+rowPad+6.5+float64(j)*8.5, st, ln); err != nil {
				return err
			}
		}
	}
	r.grid(r.y, h)
	r.y += h
	return nil
}

// grid strokes the vertical rules and the bottom line of a band of height h starting at y.
func (r *renderer) grid(y, h float64) {
	for i := range columns {
		x := columnX(i)
		r.doc.Line(x, y, x, y+h, hair)
	}
	r.doc.Line(margin+r.width, y, margin+r.width, y+h, hair)
	r.doc.Line(margin, y+h, margin+r.width, y+h, hair)
}

// table draws the lines, starting a new page (with a fresh header) when a row would not fit.
func (r *renderer) table() error {
	r.doc.Line(margin, r.y, margin+r.width, r.y, rule)
	if err := r.tableHeader(); err != nil {
		return err
	}
	st := pdf.Style{Size: bodyPt}
	for i, ln := range r.d.Lines {
		cells := map[string][]string{"sl": {fmt.Sprint(i + 1)}, "service": {ln.ServiceCode}, "unit": {ln.Unit}, "quantity": {ln.Quantity},
			"unitPrice": {r.amount(ln.UnitPriceMinor)}, "value": {r.amount(ln.ValueMinor)}, "sdRate": {r.pct(ln.SDRateBps)},
			"sd": {r.amount(ln.SDMinor)}, "vatRate": {r.pct(ln.VATRateBps)}, "vat": {r.amount(ln.VATMinor)}, "total": {r.amount(ln.TotalMinor)}}
		desc, err := r.doc.Wrap(st, ln.Description, columns[1].width-2*rowPad)
		if err != nil {
			return err
		}
		cells["description"] = desc
		svc, err := r.doc.Wrap(st, ln.ServiceCode, columns[2].width-2*rowPad)
		if err != nil {
			return err
		}
		cells["service"] = svc
		rows := 1
		for _, c := range cells {
			rows = max(rows, len(c))
		}
		h := float64(rows)*9 + 2*rowPad
		if r.y+h > r.bottom {
			r.doc.AddPage()
			r.y = margin + 8
			r.doc.Line(margin, r.y, margin+r.width, r.y, rule)
			if err := r.tableHeader(); err != nil {
				return err
			}
		}
		for ci, c := range columns {
			x := columnX(ci)
			for j, s := range cells[c.key] {
				if s == "" {
					continue
				}
				y := r.y + rowPad + 7 + float64(j)*9
				if c.right {
					if err := r.doc.TextRight(x+c.width-rowPad, y, st, s); err != nil {
						return err
					}
				} else if err := r.text(x+rowPad, y, st, s); err != nil {
					return err
				}
			}
		}
		r.grid(r.y, h)
		r.y += h
	}
	return nil
}

// totals: the sums under the value, SD, VAT and total columns, then VDS and the amount payable when VAT is withheld.
func (r *renderer) totals() error {
	st := pdf.Style{Size: labelPt, Bold: true}
	r.ensure(40)
	h := 9.0 + 2*rowPad
	y := r.y + rowPad + 7
	if err := r.text(columnX(1)+rowPad, y, st, r.l.total); err != nil {
		return err
	}
	for key, v := range map[string]int64{"value": r.d.NetMinor, "sd": r.d.SDMinor, "vat": r.d.VATMinor, "total": r.d.TotalMinor} {
		for ci, c := range columns {
			if c.key == key {
				if err := r.doc.TextRight(columnX(ci)+c.width-rowPad, y, st, r.amount(v)); err != nil {
					return err
				}
			}
		}
	}
	r.doc.Line(margin, r.y+h, margin+r.width, r.y+h, rule)
	r.y += h + 4
	if r.d.WithheldMinor > 0 {
		for _, row := range []struct {
			label string
			v     int64
		}{{r.l.withheld, -r.d.WithheldMinor}, {r.l.payable, r.d.TotalMinor - r.d.WithheldMinor}} {
			r.ensure(12)
			y := r.y + 7
			if err := r.doc.TextRight(columnX(len(columns)-1)-rowPad, y, pdf.Style{Size: labelPt}, row.label); err != nil {
				return err
			}
			if err := r.doc.TextRight(margin+r.width-rowPad, y, st, r.amount(row.v)); err != nil {
				return err
			}
			r.y += 11
		}
		r.y += 4
	}
	return nil
}

// notes prints the footer notes in small type.
func (r *renderer) notes() error {
	st := pdf.Style{Size: 6.8}
	for _, n := range r.d.Notes {
		lines, err := r.doc.Wrap(st, n, r.width)
		if err != nil {
			return err
		}
		for _, ln := range lines {
			r.ensure(9)
			if err := r.text(margin, r.y+6, st, ln); err != nil {
				return err
			}
			r.y += 9
		}
		r.y += 2
	}
	return nil
}

// signature: the responsible person's line, bottom right of the last page.
func (r *renderer) signature() error {
	r.ensure(52)
	y := r.y + 36
	x := margin + r.width*0.55
	if r.d.Signatory != "" {
		if err := r.doc.TextCenter(x+r.width*0.225, y-3, pdf.Style{Size: labelPt}, r.d.Signatory); err != nil {
			return err
		}
	}
	r.doc.Line(x, y, margin+r.width, y, hair)
	lines, err := r.doc.Wrap(pdf.Style{Size: 6.5}, r.l.signature, r.width*0.45)
	if err != nil {
		return err
	}
	for i, ln := range lines {
		if err := r.doc.TextCenter(x+r.width*0.225, y+8+float64(i)*8, pdf.Style{Size: 6.5}, ln); err != nil {
			return err
		}
	}
	r.y = y + 8 + float64(len(lines))*8
	return nil
}

// footers: "<serial> · page i of n" on every page.
func (r *renderer) footers() error {
	n := r.doc.PageCount()
	_, h := r.doc.PageSize()
	for i := 0; i < n; i++ {
		r.doc.SelectPage(i)
		if err := r.doc.TextRight(margin+r.width, h-margin+4, pdf.Style{Size: 6.5}, fmt.Sprintf("%s · %s %d/%d", r.d.Serial, r.l.page, i+1, n)); err != nil {
			return err
		}
	}
	return nil
}
