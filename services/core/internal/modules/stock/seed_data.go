package stock

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// Demo catalog of "Dhaka Threads Ltd." (seed.go). Coordination keys for other modules' seeders
// (kb/architecture/modules/stock.md §4.1):
//
//   - product id: uuid.NewSHA1(SeedNamespace, "<tenant_id>:stock-product:<SKU>") — templates AND variants;
//   - SKUs "DT-<LINE>-NNN", variants "<template SKU>-<SIZE>[-<COLOUR>]" (e.g. DT-HOOD-001-M-BLACK);
//   - live/chat codes A1…A25 on templates, "<code>-<size>[-<colour abbrev>]" on variants (A2-M-BLK);
//   - warehouses MAIN (Dhaka-Mirpur, default) and CTG (Chattogram);
//   - vendor: crm demo contact 39 "Tangail Tant Weavers Co." (uuid.NewSHA1(crm SeedNamespace, "<tenant_id>:contact:39")).

// SeedNamespace is the UUIDv5 namespace of stock's deterministic demo ids.
var SeedNamespace = uuid.MustParse("5d0c3a71-9b2e-5f4a-8c17-73746f636b00")

// crmSeedNamespace is crm's documented namespace (crm.md §4.1); stock never imports crm, it only derives the id.
var crmSeedNamespace = uuid.MustParse("6f0c7f4e-2c1b-5a7d-9e1f-63726d736565")

// SeedProductID is the deterministic id of a seeded product (template or variant) by SKU.
func SeedProductID(tenantID uuid.UUID, sku string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(fmt.Sprintf("%s:stock-product:%s", tenantID, NormalizeSKU(sku))))
}

func seedCRMContactID(tenantID uuid.UUID, n int) uuid.UUID {
	return uuid.NewSHA1(crmSeedNamespace, []byte(fmt.Sprintf("%s:%s:%v", tenantID, "contact", n)))
}

type seedCategory struct{ code, name, nameBN string }

var seedCategories = []seedCategory{
	{"winter", "Winter Wear", "শীতের পোশাক"},
	{"panjabi", "Panjabi & Sherwani", "পাঞ্জাবি ও শেরওয়ানি"},
	{"saree", "Saree", "শাড়ি"},
	{"three-piece", "Three-Piece", "থ্রি-পিস"},
	{"hijab", "Hijab & Abaya", "হিজাব ও আবায়া"},
	{"kids", "Kids Wear", "বাচ্চাদের পোশাক"},
	{"rainwear", "Rainwear", "বর্ষার পোশাক"},
	{"menswear", "Men's Casual", "ছেলেদের ক্যাজুয়াল"},
	{"accessories", "Accessories & Services", "এক্সেসরিজ ও সার্ভিস"},
}

// seedVariant is one size/colour of a template. main/ctg are opening quantities per warehouse.
type seedVariant struct {
	size, color string
	main, ctg   int64
}

type seedProduct struct {
	sku, code, name, nameBN, category, desc string
	price, cost                             int64 // taka (× 100 = minor)
	typ                                     string
	months                                  []int
	behavior                                string
	offPrice                                int64 // taka; 0 = none
	variants                                []seedVariant
	main, ctg                               int64 // opening stock of standalone products
}

var (
	seedWinter  = []int{11, 12, 1, 2}
	seedMonsoon = []int{6, 7, 8, 9}
	seedWedding = []int{12, 1, 2}
	seedEidDrop = []int{2, 3}
	sizesMLX    = func(main, ctg int64) []seedVariant {
		return []seedVariant{{"M", "", main, ctg}, {"L", "", main + 4, ctg + 2}, {"XL", "", main - 2, ctg}}
	}
)

// seedProducts is the demo catalog (24 templates). Opening stock keeps every product × warehouse at or above the
// default low_stock_threshold (5) except the two deliberate low-stock items (muffler at MAIN, Taant saree at
// MAIN under its reorder rule).
var seedProducts = []seedProduct{
	// winter (in season Nov–Feb; off season sold at the off-season price)
	{sku: "DT-WTS-001", code: "A1", name: "Thermal Inner Set", nameBN: "থার্মাল ইনার সেট", category: "winter",
		desc: "Brushed-fleece thermal top and trouser set; warm under a panjabi or shirt.", price: 1450, cost: 820,
		months: seedWinter, behavior: contracts.OffSeasonShowPrice, offPrice: 990, variants: sizesMLX(24, 10)},
	{sku: "DT-HOOD-001", code: "A2", name: "Fleece Hoodie", nameBN: "ফ্লিস হুডি", category: "winter",
		desc: "Heavy 320 GSM fleece pullover hoodie with kangaroo pocket.", price: 1850, cost: 1050,
		months: seedWinter, behavior: contracts.OffSeasonShowPrice, offPrice: 1290, variants: []seedVariant{
			{"M", "Black", 18, 8}, {"L", "Black", 22, 10}, {"XL", "Black", 14, 6},
			{"M", "Maroon", 12, 6}, {"L", "Maroon", 16, 6}, {"XL", "Maroon", 10, 5}}},
	{sku: "DT-JKT-001", code: "A3", name: "Puffer Jacket", nameBN: "পাফার জ্যাকেট", category: "winter",
		desc: "Water-resistant quilted puffer jacket with hood.", price: 3450, cost: 2100,
		months: seedWinter, behavior: contracts.OffSeasonShowPrice, offPrice: 2490, variants: sizesMLX(12, 6)},
	{sku: "DT-SHWL-001", code: "A4", name: "Kashmiri Shawl", nameBN: "কাশ্মীরি শাল", category: "winter",
		desc: "Soft woollen shawl with hand-embroidered border.", price: 2200, cost: 1300,
		months: seedWinter, behavior: contracts.OffSeasonShowPrice, offPrice: 1690, main: 20, ctg: 8},
	{sku: "DT-MUF-001", code: "A5", name: "Woolen Muffler", nameBN: "উলের মাফলার", category: "winter",
		desc: "Knitted woollen muffler, unisex.", price: 450, cost: 220,
		months: seedWinter, behavior: contracts.OffSeasonShowPrice, offPrice: 350, main: 3, ctg: 9}, // low stock at MAIN
	// panjabi (event pricing: Eid ul-Fitr, Eid ul-Adha)
	{sku: "DT-PNJ-001", code: "A6", name: "Eid Cotton Panjabi", nameBN: "ঈদ কটন পাঞ্জাবি", category: "panjabi",
		desc: "Breathable cotton panjabi with chikan embroidery on the placket.", price: 2450, cost: 1350,
		variants: []seedVariant{{"38", "", 10, 5}, {"40", "", 16, 6}, {"42", "", 16, 6}, {"44", "", 8, 5}}},
	{sku: "DT-PNJ-002", code: "A7", name: "Silk Embroidered Panjabi", nameBN: "সিল্ক এমব্রয়ডারি পাঞ্জাবি", category: "panjabi",
		desc: "Half-silk panjabi with zari embroidery; festive wear.", price: 3950, cost: 2300,
		variants: []seedVariant{{"40", "", 8, 5}, {"42", "", 10, 5}, {"44", "", 6, 5}}},
	{sku: "DT-SHW-001", code: "A8", name: "Wedding Sherwani", nameBN: "বিয়ের শেরওয়ানি", category: "panjabi",
		desc: "Jacquard sherwani for the wedding season (Dec–Feb).", price: 8900, cost: 5600,
		months: seedWedding, behavior: contracts.OffSeasonShowPrice, offPrice: 7900, variants: []seedVariant{{"40", "", 6, 5}, {"42", "", 7, 5}}},
	{sku: "DT-PRE-001", code: "A9", name: "Eid 2027 Designer Panjabi (Pre-order)", nameBN: "ঈদ ২০২৭ ডিজাইনার পাঞ্জাবি (প্রি-অর্ডার)",
		category: "panjabi", desc: "Next Eid collection — book now, ships from February.", price: 4950, cost: 2900,
		months: seedEidDrop, behavior: contracts.OffSeasonPreOrder}, // no stock yet: pre-order only
	// saree (Durga Puja, Pohela Boishakh)
	{sku: "DT-SAR-001", code: "A10", name: "Tangail Taant Saree", nameBN: "টাঙ্গাইল তাঁতের শাড়ি", category: "saree",
		desc: "Handloom cotton taant saree from Tangail.", price: 2850, cost: 1700, main: 5, ctg: 6}, // under reorder rule min 8
	{sku: "DT-SAR-002", code: "A11", name: "Puja Special Jamdani Saree", nameBN: "পূজা স্পেশাল জামদানি শাড়ি", category: "saree",
		desc: "Dhakai jamdani with festive motifs; Durga Puja collection.", price: 7500, cost: 4800, main: 9, ctg: 5},
	{sku: "DT-SAR-003", code: "A12", name: "Katan Silk Saree", nameBN: "কাতান সিল্ক শাড়ি", category: "saree",
		desc: "Mirpur katan silk saree for weddings.", price: 5600, cost: 3500, main: 8, ctg: 5},
	// three-piece
	{sku: "DT-3PC-001", code: "A13", name: "Lawn Three-Piece", nameBN: "লন থ্রি-পিস", category: "three-piece",
		desc: "Unstitched printed lawn three-piece (kameez, salwar, dupatta).", price: 1950, cost: 1100,
		variants: []seedVariant{{"", "Peach", 15, 6}, {"", "Mint", 12, 6}, {"", "Navy", 10, 5}}},
	{sku: "DT-3PC-002", code: "A14", name: "Embroidered Georgette Three-Piece", nameBN: "এমব্রয়ডারি জর্জেট থ্রি-পিস",
		category: "three-piece", desc: "Stitched georgette three-piece with sequin embroidery.", price: 3250, cost: 1900,
		variants: sizesMLX(10, 5)},
	// hijab & abaya
	{sku: "DT-HJB-001", code: "A15", name: "Jersey Hijab", nameBN: "জার্সি হিজাব", category: "hijab",
		desc: "Stretchy premium jersey hijab, non-slip.", price: 350, cost: 160, variants: []seedVariant{
			{"", "Black", 40, 15}, {"", "Navy", 30, 12}, {"", "Beige", 25, 10}, {"", "Maroon", 20, 8}}},
	{sku: "DT-HJB-002", code: "A16", name: "Chiffon Hijab", nameBN: "শিফন হিজাব", category: "hijab",
		desc: "Lightweight crinkle chiffon hijab.", price: 420, cost: 190, main: 35, ctg: 12},
	{sku: "DT-ABY-001", code: "A17", name: "Dubai Abaya", nameBN: "দুবাই আবায়া", category: "hijab",
		desc: "Nida fabric abaya with embroidered sleeves.", price: 3850, cost: 2300,
		variants: []seedVariant{{"52", "", 8, 5}, {"54", "", 10, 5}, {"56", "", 7, 5}}},
	// kids
	{sku: "DT-KID-001", code: "A18", name: "Kids Eid Panjabi", nameBN: "বাচ্চাদের ঈদ পাঞ্জাবি", category: "kids",
		desc: "Cotton panjabi for boys with matching pajama.", price: 1250, cost: 650,
		variants: []seedVariant{{"4Y", "", 12, 6}, {"6Y", "", 14, 6}, {"8Y", "", 10, 5}}},
	{sku: "DT-KID-002", code: "A19", name: "Kids Cotton Frock", nameBN: "বাচ্চাদের কটন ফ্রক", category: "kids",
		desc: "Soft cotton frock with smocked bodice.", price: 950, cost: 480,
		variants: []seedVariant{{"2Y", "", 10, 5}, {"4Y", "", 12, 6}, {"6Y", "", 9, 5}}},
	{sku: "DT-KID-003", code: "A20", name: "Kids Winter Romper", nameBN: "বাচ্চাদের শীতের রম্পার", category: "kids",
		desc: "Hooded fleece romper for babies.", price: 1150, cost: 600, months: seedWinter, behavior: contracts.OffSeasonShowPrice,
		offPrice: 850, variants: []seedVariant{{"6M", "", 8, 5}, {"12M", "", 10, 5}, {"18M", "", 8, 5}}},
	// rainwear (monsoon Jun–Sep; hidden off season)
	{sku: "DT-RAIN-001", code: "A21", name: "Monsoon Raincoat", nameBN: "বর্ষার রেইনকোট", category: "rainwear",
		desc: "Two-piece PVC-coated raincoat with hood (jacket + trouser).", price: 1650, cost: 900,
		months: seedMonsoon, behavior: contracts.OffSeasonHide, variants: sizesMLX(10, 7)},
	{sku: "DT-UMB-001", code: "A22", name: "Folding Umbrella", nameBN: "ফোল্ডিং ছাতা", category: "rainwear",
		desc: "Three-fold windproof umbrella.", price: 550, cost: 280, main: 30, ctg: 15},
	// menswear
	{sku: "DT-TSH-001", code: "A23", name: "Graphic T-Shirt", nameBN: "গ্রাফিক টি-শার্ট", category: "menswear",
		desc: "180 GSM combed-cotton tee with Dhaka street art print.", price: 650, cost: 320, variants: []seedVariant{
			{"M", "", 25, 10}, {"L", "", 30, 12}, {"XL", "", 20, 8}, {"XXL", "", 10, 5}}},
	{sku: "DT-POLO-001", code: "A24", name: "Pique Polo Shirt", nameBN: "পিকে পোলো শার্ট", category: "menswear",
		desc: "Classic pique polo with contrast tipping.", price: 990, cost: 520, variants: sizesMLX(15, 6)},
	// services
	{sku: "DT-GIFT-001", code: "A25", name: "Gift Wrapping", nameBN: "গিফট র‍্যাপিং", category: "accessories",
		desc: "Festive gift wrapping with a handwritten card.", price: 100, cost: 0, typ: TypeService},
}

var colorAbbrev = map[string]string{"black": "BLK", "maroon": "MRN", "navy": "NVY", "beige": "BGE", "peach": "PCH",
	"mint": "MNT", "red": "RED", "green": "GRN", "white": "WHT"}

func (v seedVariant) attrs() map[string]string {
	a := map[string]string{}
	if v.size != "" {
		a["size"] = v.size
	}
	if v.color != "" {
		a["color"] = v.color
	}
	return a
}

// code is the live code of a variant: "<template code>-<size>[-<colour abbrev>]".
func (v seedVariant) code(base string) string {
	parts := []string{base}
	if v.size != "" {
		parts = append(parts, strings.ToUpper(v.size))
	}
	if v.color != "" {
		c, ok := colorAbbrev[strings.ToLower(v.color)]
		if !ok {
			c = strings.ToUpper(v.color)
			if len(c) > 3 {
				c = c[:3]
			}
		}
		parts = append(parts, c)
	}
	return strings.Join(parts, "-")
}

// ean13 makes a deterministic in-store EAN-13 (prefix 20 = restricted circulation) for seed item n.
func ean13(n int) string {
	body := fmt.Sprintf("20%010d", 2026000000+n)
	sum := 0
	for i, r := range body {
		d := int(r - '0')
		if i%2 == 1 {
			d *= 3
		}
		sum += d
	}
	return body + fmt.Sprint((10-sum%10)%10)
}

// seedEvent is a price event. occurrences are the (local) anchor dates by year; the seeder picks the first
// window that has not ended yet, so the demo always shows upcoming festivals relative to the seed date.
type seedEvent struct {
	codePfx, name, nameBN, kind, scope, target string // target: category code or product SKU ("" for all)
	pct                                        int    // percent off in bps
	price                                      int64  // fixed price in taka (product scope)
	priority                                   int
	anchors                                    []string // YYYY-MM-DD (Eid day, Dashami, ...)
	before, after                              int      // window: anchor − before days … anchor + after days (end exclusive)
	yearly                                     string   // MM-DD anchor repeated every year (instead of anchors)
}

var seedEvents = []seedEvent{
	{codePfx: "winter_sale", name: "Winter Sale", nameBN: "শীতের সেল", kind: EventSeason, scope: ScopeCategory, target: "winter",
		pct: 2000, yearly: "12-01", before: 0, after: 31},
	{codePfx: "eid_ul_fitr", name: "Eid ul-Fitr", nameBN: "ঈদুল ফিতর", kind: EventFestival, scope: ScopeCategory, target: "panjabi",
		pct: 1500, priority: 10, anchors: []string{"2026-03-20", "2027-03-10", "2028-02-27", "2029-02-15", "2030-02-05"},
		before: 12, after: 3},
	{codePfx: "eid_ul_fitr_silk", name: "Eid ul-Fitr: Silk Panjabi offer", nameBN: "ঈদুল ফিতর: সিল্ক পাঞ্জাবি অফার",
		kind: EventFestival, scope: ScopeProduct, target: "DT-PNJ-002", price: 3450, priority: 20,
		anchors: []string{"2026-03-20", "2027-03-10", "2028-02-27", "2029-02-15", "2030-02-05"}, before: 12, after: 3},
	{codePfx: "pohela_boishakh", name: "Pohela Boishakh", nameBN: "পহেলা বৈশাখ", kind: EventFestival, scope: ScopeAll,
		pct: 1000, priority: -10, yearly: "04-14", before: 6, after: 2},
	{codePfx: "eid_ul_adha", name: "Eid ul-Adha", nameBN: "ঈদুল আজহা", kind: EventFestival, scope: ScopeCategory, target: "panjabi",
		pct: 1000, priority: 10, anchors: []string{"2026-05-27", "2027-05-17", "2028-05-05", "2029-04-24", "2030-04-13"},
		before: 10, after: 3},
	{codePfx: "durga_puja", name: "Durga Puja", nameBN: "দুর্গাপূজা", kind: EventFestival, scope: ScopeCategory, target: "saree",
		pct: 1200, priority: 10, anchors: []string{"2026-10-21", "2027-10-10", "2028-09-28", "2029-10-17", "2030-10-06"},
		before: 8, after: 1},
}

// window returns the first [start, end) of the event that ends after now (local midnight boundaries) and its year.
func (e seedEvent) window(now time.Time, loc *time.Location) (time.Time, time.Time, int, bool) {
	var anchors []time.Time
	if e.yearly != "" {
		y := now.In(loc).Year()
		for _, yy := range []int{y - 1, y, y + 1, y + 2} {
			if t, err := time.ParseInLocation("2006-01-02", fmt.Sprintf("%d-%s", yy, e.yearly), loc); err == nil {
				anchors = append(anchors, t)
			}
		}
	} else {
		for _, a := range e.anchors {
			if t, err := time.ParseInLocation("2006-01-02", a, loc); err == nil {
				anchors = append(anchors, t)
			}
		}
	}
	for _, a := range anchors {
		start, end := a.AddDate(0, 0, -e.before), a.AddDate(0, 0, e.after)
		if end.After(now) {
			return start, end, a.Year(), true
		}
	}
	return time.Time{}, time.Time{}, 0, false
}
