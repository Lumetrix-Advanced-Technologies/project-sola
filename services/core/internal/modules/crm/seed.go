package crm

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Demo data for "Dhaka Threads Ltd." (a Dhaka clothing brand selling on
// Messenger, Instagram and WhatsApp with cash on delivery).
//
// Coordination keys for other modules' seeders (documented in
// kb/architecture/modules/crm.md §4.1):
//
//   - phone of demo contact NN (01–40): "+880" + op + "115000" + NN, where op
//     cycles 17, 18, 19, 15, 16, 13 (NN=01 → +8801711500001, NN=02 →
//     +8801811500002 …). Contacts 22, 25, 30 have no phone (chat only).
//   - contact id: uuid.NewSHA1(SeedNamespace, "<tenant_id>:contact:NN").
//   - Messenger PSID "24" + 14 digits (7310000000 + NN·7919), Instagram IGSID
//     "17841" + 11 digits (40000000000 + NN·104729), WhatsApp wa_id = phone
//     digits without "+".
//
// The order history below is crm's *imported* history (crm.order_facts,
// source "import": pre-Owletly orders migrated from the merchant's sheet); real
// orders seeded by sales arrive through sales.order.* and add to it.

// SeedNamespace is the UUIDv5 namespace of crm's deterministic demo ids.
var SeedNamespace = uuid.MustParse("6f0c7f4e-2c1b-5a7d-9e1f-63726d736565")

func seedID(tenantID uuid.UUID, kind string, key any) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(fmt.Sprintf("%s:%s:%v", tenantID, kind, key)))
}

var seedOps = []string{"17", "18", "19", "15", "16", "13"}

// SeedPhone returns the E.164 phone of demo contact n (1–40).
func SeedPhone(n int) string { return fmt.Sprintf("+880%s115000%02d", seedOps[(n-1)%len(seedOps)], n) }

func seedPSID(n int) string  { return fmt.Sprintf("24%014d", 7310000000+n*7919) }
func seedIGSID(n int) string { return fmt.Sprintf("17841%011d", 40000000000+n*104729) }

type seedContact struct {
	n         int
	name      string
	kind      Kind
	district  string
	area      string
	line1     string
	locale    string
	channel   contracts.Channel
	extra     []contracts.Channel // further identities
	noPhone   bool
	email     string
	tags      []string
	lifecycle Lifecycle
	optIn     bool
	history   string // "d300:2450,r30:1800" — status letter + days ago : total in BDT
	risk      int    // >0: latest shield score
	notes     string
}

var seedContacts = []seedContact{
	{n: 1, name: "Farhana Akter", district: "Dhaka", area: "Dhanmondi", line1: "House 23, Road 7/A", locale: LocaleBN, channel: contracts.ChannelMessenger,
		extra: []contracts.Channel{contracts.ChannelWhatsApp}, email: "farhana.akter@example.com", tags: []string{"vip", "saree-lover", "winter"},
		lifecycle: LifecycleCustomer, optIn: true, history: "d620:4850,d540:3200,d430:6400,d300:2450,d210:5200,d120:3800,d45:7200,d12:2950",
		notes: "Prefers delivery after 5pm. Loves Tangail cotton sarees."},
	{n: 2, name: "Rakibul Hasan", district: "Dhaka", area: "Mirpur 10", line1: "Flat 4B, Block C, Section 10", locale: LocaleBanglish,
		channel: contracts.ChannelMessenger, tags: []string{"panjabi", "eid-2026"}, lifecycle: LifecycleCustomer, optIn: true, history: "d400:2200,d180:3450,d60:2800"},
	{n: 3, name: "শারমিন সুলতানা", district: "Chattogram", area: "Agrabad", line1: "Agrabad C/A, Road 2, House 11", locale: LocaleBN,
		channel: contracts.ChannelWhatsApp, extra: []contracts.Channel{contracts.ChannelMessenger}, tags: []string{"vip", "winter"},
		lifecycle: LifecycleCustomer, optIn: true, history: "d700:5600,d500:4200,d380:8900,d260:3600,d150:7400,d40:6100,d9:3300"},
	{n: 4, name: "Tanvir Ahmed", district: "Dhaka", area: "Gulshan 2", line1: "Road 71, House 9", locale: LocaleEN, channel: contracts.ChannelInstagram,
		email: "tanvir.ahmed@example.com", tags: []string{"vip", "panjabi"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d350:9800,d200:12400,d95:7600,d20:15800", notes: "Buys corporate gifts for his team every winter."},
	{n: 5, name: "Mahmuda Khatun", district: "Rajshahi", area: "Shaheb Bazar", line1: "Holding 112, Shaheb Bazar Road", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"winter"}, lifecycle: LifecycleCustomer, history: "d330:1850,d25:2650"},
	{n: 6, name: "Sabbir Rahman", district: "Sylhet", area: "Zindabazar", line1: "Lamabazar Lane 3", locale: LocaleBanglish,
		channel: contracts.ChannelMessenger, tags: []string{TagRiskHigh}, lifecycle: LifecycleCustomer, history: "d200:1950,r140:2400,r75:3100", risk: 82,
		notes: "Refused two parcels. Ask for the delivery charge in advance."},
	{n: 7, name: "Jannatul Ferdous", district: "Dhaka", area: "Uttara Sector 7", line1: "Road 18, House 41", locale: LocaleBN,
		channel: contracts.ChannelInstagram, tags: []string{"saree-lover", "eid-2026"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d260:5400,d100:6200,d30:4800"},
	{n: 8, name: "Arif Hossain", district: "Khulna", area: "Sonadanga", line1: "Sonadanga R/A, Road 4", locale: LocaleBanglish,
		channel: contracts.ChannelWhatsApp, tags: []string{"panjabi"}, lifecycle: LifecycleCustomer, optIn: true, history: "d420:2100,d260:1750"},
	{n: 9, name: "Nadia Islam", district: "Dhaka", area: "Bashundhara R/A", line1: "Block D, Road 5, House 210", locale: LocaleEN,
		channel: contracts.ChannelInstagram, extra: []contracts.Channel{contracts.ChannelWhatsApp}, email: "nadia.islam@example.com",
		tags: []string{"vip", "winter", "saree-lover"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d500:8200,d390:11000,d270:9400,d160:13500,d70:10200,d15:8800", notes: "Planning her sister's wedding in January."},
	{n: 10, name: "Shakil Mia", district: "Gazipur", area: "Tongi", line1: "Station Road, Tongi Bazar", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{TagRiskHigh}, lifecycle: LifecycleLead, history: "r60:1650,r20:2250", risk: 88},
	{n: 11, name: "Ruma Begum", district: "Narayanganj", area: "Fatullah", line1: "Pagla Bazar, Holding 7", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"winter"}, lifecycle: LifecycleCustomer, optIn: true, history: "d310:1450,d50:1950"},
	{n: 12, name: "Imran Kabir", district: "Cumilla", area: "Kandirpar", line1: "Kandirpar Mor, 2nd floor", locale: LocaleBanglish,
		channel: contracts.ChannelWhatsApp, tags: []string{"panjabi"}, lifecycle: LifecycleCustomer, optIn: true, history: "d380:3200,d190:2800"},
	{n: 13, name: "Tasnim Chowdhury", district: "Dhaka", area: "Banani", line1: "Road 11, House 62", locale: LocaleEN,
		channel: contracts.ChannelInstagram, email: "tasnim.c@example.com", tags: []string{"vip", "live-buyer"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d210:7600,d130:9200,d65:6800,d18:11200"},
	{n: 14, name: "মোঃ জসিম উদ্দিন", district: "Bogura", area: "Satmatha", line1: "Jhawtola, Holding 18", locale: LocaleBN,
		channel: contracts.ChannelMessenger, lifecycle: LifecycleCustomer, history: "d160:2400"},
	{n: 15, name: "Sumaiya Rahman", district: "Dhaka", area: "Mohammadpur", line1: "Tajmahal Road, House 14/2", locale: LocaleBanglish,
		channel: contracts.ChannelMessenger, tags: []string{"eid-2026", "live-buyer"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d90:3300,d35:2700,s3:3900"},
	{n: 16, name: "Kamrul Islam", district: "Mymensingh", area: "Ganginarpar", line1: "Choto Bazar Road 9", locale: LocaleBN,
		channel: contracts.ChannelWhatsApp, tags: []string{TagRiskHigh}, lifecycle: LifecycleCustomer, history: "d250:2100,r110:2900,t80:3400", risk: 76},
	{n: 17, name: "Lamia Haque", district: "Dhaka", area: "Dhanmondi", line1: "Road 27 (old), House 5", locale: LocaleEN,
		channel: contracts.ChannelInstagram, tags: []string{"saree-lover"}, lifecycle: LifecycleCustomer, optIn: true, history: "d45:5200"},
	{n: 18, name: "Rafiul Karim", district: "Rangpur", area: "Jahaj Company More", line1: "Station Road, Holding 31", locale: LocaleBanglish,
		channel: contracts.ChannelMessenger, tags: []string{"winter"}, lifecycle: LifecycleCustomer, history: "d340:1900,d100:2300"},
	{n: 19, name: "Afsana Mimi", district: "Barishal", area: "Sadar Road", line1: "Sadar Road, Holding 77", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"winter", "eid-2026"}, lifecycle: LifecycleCustomer, optIn: true, history: "d200:2600,d28:3150"},
	{n: 20, name: "Zahid Hasan", district: "Dhaka", area: "Motijheel", line1: "Dilkusha C/A 45, 6th floor", locale: LocaleEN,
		channel: contracts.ChannelWhatsApp, tags: []string{"panjabi"}, lifecycle: LifecycleCustomer, history: "d75:4100,c40:2600"},
	{n: 21, name: "Mehjabin Nahar", district: "Dhaka", area: "Khilgaon", line1: "Taltola, Road 3", locale: LocaleBN,
		channel: contracts.ChannelWhatsApp, tags: []string{"ctwa-lead"}, lifecycle: LifecycleLead, optIn: true},
	{n: 22, name: "Riyad Mahmud", district: "Chattogram", locale: LocaleBanglish, channel: contracts.ChannelInstagram, noPhone: true, lifecycle: LifecycleLead},
	{n: 23, name: "Puja Saha", district: "Dhaka", area: "Wari", line1: "Rankin Street 12", locale: LocaleBN, channel: contracts.ChannelMessenger,
		tags: []string{"saree-lover"}, lifecycle: LifecycleLead, optIn: true},
	{n: 24, name: "Asif Iqbal", district: "Sylhet", area: "Ambarkhana", locale: LocaleBanglish, channel: contracts.ChannelWhatsApp,
		tags: []string{"ctwa-lead", "wholesale"}, lifecycle: LifecycleLead},
	{n: 25, name: "Sadia Afrin", district: "Dhaka", locale: LocaleEN, channel: contracts.ChannelInstagram, noPhone: true, lifecycle: LifecycleLead,
		tags: []string{"live-buyer"}},
	{n: 26, name: "Habibur Rahman", district: "Jashore", area: "Rail Road", line1: "Rail Road, Holding 52", locale: LocaleBN,
		channel: contracts.ChannelMessenger, lifecycle: LifecycleLead},
	{n: 27, name: "Nowshin Tabassum", district: "Dhaka", area: "Lalmatia", line1: "Block E, House 8", locale: LocaleEN,
		channel: contracts.ChannelInstagram, tags: []string{"live-buyer"}, lifecycle: LifecycleLead, optIn: true},
	{n: 28, name: "Mizanur Rahman", district: "Feni", area: "Trunk Road", line1: "Trunk Road, Holding 101", locale: LocaleBN,
		channel: contracts.ChannelMessenger, lifecycle: LifecycleLead, history: "c15:2200"},
	{n: 29, name: "Tahmina Akhter", district: "Cox's Bazar", area: "Kolatoli", line1: "Kolatoli Road, Hotel Motel Zone", locale: LocaleBN,
		channel: contracts.ChannelWhatsApp, tags: []string{"winter"}, lifecycle: LifecycleLead, optIn: true},
	{n: 30, name: "Rasel Ahmed", district: "Tangail", locale: LocaleBanglish, channel: contracts.ChannelMessenger, noPhone: true, lifecycle: LifecycleLead},
	{n: 31, name: "Shirin Akter", district: "Dhaka", area: "Shyamoli", line1: "Ring Road, House 3/7", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"vip", "winter"}, lifecycle: LifecycleCustomer, optIn: true,
		history: "d600:6200,d450:7400,d300:5900,d180:8800,d55:9900"},
	{n: 32, name: "Noman Siddique", district: "Chattogram", area: "GEC", line1: "O.R. Nizam Road, House 19", locale: LocaleEN,
		channel: contracts.ChannelInstagram, tags: []string{"panjabi", "eid-2026"}, lifecycle: LifecycleCustomer, optIn: true, history: "d140:4600,d22:5100"},
	{n: 33, name: "Fahima Yasmin", district: "Dinajpur", area: "Sadar", line1: "Balubari, Holding 66", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"winter"}, lifecycle: LifecycleCustomer, optIn: true, history: "d230:1600"},
	{n: 34, name: "Saiful Islam", district: "Narsingdi", area: "Sadar", line1: "Bashail Road 4", locale: LocaleBanglish,
		channel: contracts.ChannelWhatsApp, tags: []string{TagRiskHigh}, lifecycle: LifecycleLead, history: "r35:2750", risk: 71},
	{n: 35, name: "Rehana Parvin", district: "Dhaka", area: "Badda", line1: "Merul Badda, Road 6", locale: LocaleBN,
		channel: contracts.ChannelMessenger, tags: []string{"eid-2026"}, lifecycle: LifecycleCustomer, optIn: true, history: "d70:2350,d10:2950"},
	{n: 36, name: "Rangdhonu Boutique", kind: KindCompany, district: "Dhaka", area: "New Market", line1: "Chandni Chawk, Shop 214",
		locale: LocaleEN, channel: contracts.ChannelWhatsApp, email: "orders@rangdhonu.example", tags: []string{"wholesale", "vip"},
		lifecycle: LifecycleCustomer, history: "d300:84000,d150:126000,d40:96000", notes: "Reseller. 30% advance, balance on delivery."},
	{n: 37, name: "Nakshi Kantha House", kind: KindCompany, district: "Sylhet", area: "Zindabazar", line1: "Al-Hamra Shopping City, Level 3",
		locale: LocaleEN, channel: contracts.ChannelMessenger, tags: []string{"wholesale"}, lifecycle: LifecycleCustomer,
		history: "d220:56000,d60:72000"},
	{n: 38, name: "Chittagong Fashion Hub", kind: KindCompany, district: "Chattogram", area: "Tamakumandi Lane", line1: "Reazuddin Bazar, Shop 41",
		locale: LocaleEN, channel: contracts.ChannelWhatsApp, tags: []string{"wholesale"}, lifecycle: LifecycleLead,
		notes: "Opening a second outlet in GEC; evaluating suppliers."},
	{n: 39, name: "Tangail Tant Weavers Co.", kind: KindCompany, district: "Tangail", area: "Pathrail", line1: "Pathrail Bazar",
		locale: LocaleBN, channel: contracts.ChannelWhatsApp, tags: []string{"supplier"}, lifecycle: LifecycleVendor,
		notes: "Supplies handloom saree fabric. Net 30."},
	{n: 40, name: "Shuvo (prank orders)", district: "Dhaka", area: "Jatrabari", locale: LocaleBanglish, channel: contracts.ChannelMessenger,
		tags: []string{TagRiskHigh, "prank"}, lifecycle: LifecycleBlocked, history: "r50:3000,r45:2800,r30:3500", risk: 96,
		notes: "Three fake orders in a month. Do not ship."},
}

type seedOrder struct {
	status  contracts.OrderStatus
	daysAgo int
	total   int64 // minor units
}

// parseHistory parses "d300:2450,r30:1800" (BDT, whole taka).
func parseHistory(h string) ([]seedOrder, error) {
	var out []seedOrder
	for _, part := range splitList(h) {
		code, amt, ok := strings.Cut(part, ":")
		if !ok || len(code) < 2 {
			return nil, fmt.Errorf("crm seed: bad history %q", part)
		}
		days, err := strconv.Atoi(code[1:])
		if err != nil {
			return nil, err
		}
		taka, err := strconv.ParseInt(amt, 10, 64)
		if err != nil {
			return nil, err
		}
		st, ok := map[byte]contracts.OrderStatus{'d': contracts.StatusDelivered, 'r': contracts.StatusRefused, 't': contracts.StatusReturned,
			'c': contracts.StatusCancelled, 's': contracts.StatusDispatched}[code[0]]
		if !ok {
			return nil, fmt.Errorf("crm seed: bad status %q", code)
		}
		out = append(out, seedOrder{status: st, daysAgo: days, total: taka * 100})
	}
	return out, nil
}

type seedDeal struct {
	key       string
	contact   int
	title     string
	valueTaka int64
	stage     string
	daysAgo   int // created
	stageDays int // entered current stage
	closeIn   int // expected close (days from now; 0 = none)
	lost      string
	source    DealSource
}

var seedDeals = []seedDeal{
	{key: "eid-restock", contact: 36, title: "Eid-ul-Adha panjabi restock — 300 pcs", valueTaka: 360000, stage: "Negotiation", daysAgo: 21, stageDays: 3, closeIn: 10},
	{key: "winter-shawls", contact: 36, title: "Winter shawl consignment — 150 pcs", valueTaka: 195000, stage: "Won", daysAgo: 70, stageDays: 40},
	{key: "nakshi-sarees", contact: 37, title: "Nakshi kantha saree bulk order", valueTaka: 240000, stage: "Quoted", daysAgo: 12, stageDays: 4, closeIn: 20},
	{key: "cfh-opening", contact: 38, title: "Opening stock: hoodies & joggers", valueTaka: 450000, stage: "Qualified", daysAgo: 9, stageDays: 6, closeIn: 30},
	{key: "cfh-trial", contact: 38, title: "Trial order — 50 panjabis", valueTaka: 60000, stage: "New", daysAgo: 2, stageDays: 2, closeIn: 14},
	{key: "tanvir-gifts", contact: 4, title: "Corporate gift hampers (40 staff)", valueTaka: 120000, stage: "Quoted", daysAgo: 30, stageDays: 25, closeIn: 5},
	{key: "nadia-bridal", contact: 9, title: "Bridal saree package", valueTaka: 85000, stage: "Negotiation", daysAgo: 16, stageDays: 2, closeIn: 25},
	{key: "tasnim-hoodies", contact: 13, title: "Office winter hoodies — 25 pcs", valueTaka: 62500, stage: "Won", daysAgo: 45, stageDays: 20},
	{key: "zahid-family", contact: 20, title: "Family Eid panjabi set (8 pcs)", valueTaka: 28000, stage: "Lost", daysAgo: 50, stageDays: 35,
		lost: "Bought from a local tailor"},
	{key: "boishakh-preorder", contact: 37, title: "Pohela Boishakh collection pre-order", valueTaka: 180000, stage: "New", daysAgo: 1, stageDays: 1, closeIn: 60},
	{key: "holud-outfits", contact: 21, title: "Holud function outfits (6 sets)", valueTaka: 36000, stage: "Qualified", daysAgo: 6, stageDays: 3, closeIn: 12,
		source: DealSource{Kind: "ad", Channel: "whatsapp", CampaignID: "winter-wedding-2026"}},
	{key: "asif-wholesale", contact: 24, title: "Wholesale enquiry from WhatsApp ad", valueTaka: 75000, stage: "New", daysAgo: 4, stageDays: 4, closeIn: 21,
		source: DealSource{Kind: "ad", Channel: "whatsapp", CampaignID: "ctwa-wholesale-nov"}},
}

type seedActivity struct {
	key      string
	contact  int
	deal     string // seedDeal key
	typ      ActivityType
	subject  string
	body     string
	daysAgo  int  // created
	dueIn    *int // days from now (tasks/meetings)
	doneDays *int // completed N days ago (tasks)
}

func ip(n int) *int { return &n }

var seedActivities = []seedActivity{
	{key: "a01", contact: 1, typ: ActivityCall, subject: "Confirmed size for the winter shawl order", body: "Wants the maroon one; free size is fine.", daysAgo: 12},
	{key: "a02", contact: 1, typ: ActivityNote, subject: "Prefers delivery after 5pm", daysAgo: 45},
	{key: "a03", contact: 3, typ: ActivityMessage, subject: "Sent the new winter catalogue on WhatsApp", daysAgo: 9},
	{key: "a04", contact: 4, deal: "tanvir-gifts", typ: ActivityCall, subject: "Discussed hamper contents and budget", body: "Budget ৳3,000 per person; wants panjabi + attar.", daysAgo: 28},
	{key: "a05", contact: 4, deal: "tanvir-gifts", typ: ActivityTask, subject: "Send revised gift hamper quote to Tanvir", daysAgo: 25, dueIn: ip(-2)},
	{key: "a06", contact: 9, deal: "nadia-bridal", typ: ActivityMeeting, subject: "Showroom visit — bridal saree trial", daysAgo: 3, dueIn: ip(2)},
	{key: "a07", contact: 9, deal: "nadia-bridal", typ: ActivityTask, subject: "Follow up on the bridal package discount", daysAgo: 2, dueIn: ip(0)},
	{key: "a08", contact: 6, typ: ActivityTask, subject: "Call Sabbir before dispatching his next order (2 refusals)", daysAgo: 1, dueIn: ip(0)},
	{key: "a09", contact: 36, deal: "eid-restock", typ: ActivityCall, subject: "Negotiated 8% volume discount", body: "They want 60 days to pay the balance; offered 45.", daysAgo: 3},
	{key: "a10", contact: 36, deal: "eid-restock", typ: ActivityTask, subject: "Send fabric swatches to Rangdhonu Boutique", daysAgo: 3, dueIn: ip(1)},
	{key: "a11", contact: 37, deal: "nakshi-sarees", typ: ActivityTask, subject: "Confirm kantha stitch lead time with Tangail weavers", daysAgo: 4, dueIn: ip(3)},
	{key: "a12", contact: 37, deal: "nakshi-sarees", typ: ActivityNote, subject: "Quote sent: ৳2,40,000 incl. delivery to Sylhet", daysAgo: 4},
	{key: "a13", contact: 38, deal: "cfh-opening", typ: ActivityMeeting, subject: "Video call with Chittagong Fashion Hub owner", daysAgo: 6, dueIn: ip(4)},
	{key: "a14", contact: 38, deal: "cfh-opening", typ: ActivityTask, subject: "Share wholesale price list (hoodies & joggers)", daysAgo: 6, dueIn: ip(-1)},
	{key: "a15", contact: 39, typ: ActivityTask, subject: "Collect updated payment terms from Tangail Tant Weavers", daysAgo: 20, dueIn: ip(-14), doneDays: ip(13)},
	{key: "a16", contact: 39, typ: ActivityCall, subject: "Ordered 400 m handloom cotton for the Boishakh line", daysAgo: 8},
	{key: "a17", contact: 13, deal: "tasnim-hoodies", typ: ActivityNote, subject: "Hoodies delivered to the Banani office; invoice paid", daysAgo: 20},
	{key: "a18", contact: 21, deal: "holud-outfits", typ: ActivityMessage, subject: "Shared holud colour combos (yellow & green)", daysAgo: 3},
	{key: "a19", contact: 21, deal: "holud-outfits", typ: ActivityTask, subject: "Send measurements form to Mehjabin", daysAgo: 3, dueIn: ip(1)},
	{key: "a20", contact: 24, deal: "asif-wholesale", typ: ActivityTask, subject: "Qualify Asif's wholesale volume and city", daysAgo: 4, dueIn: ip(0)},
	{key: "a21", contact: 15, typ: ActivityCall, subject: "Live-stream buyer: confirmed address for the dispatched parcel", daysAgo: 3},
	{key: "a22", contact: 40, typ: ActivityNote, subject: "Blocked after three fake orders", body: "All three parcels refused; phone switched off.", daysAgo: 29},
	{key: "a23", contact: 8, typ: ActivityTask, subject: "Win-back: send Arif the new panjabi collection", daysAgo: 1, dueIn: ip(5)},
	{key: "a24", contact: 31, typ: ActivityMessage, subject: "Thanked Shirin for her fifth order", daysAgo: 54},
	{key: "a25", contact: 10, typ: ActivityNote, subject: "Second refusal — require advance before next dispatch", daysAgo: 20},
}

var seedSegments = []SegmentInput{
	{Name: "Winter buyers", Description: "Opted-in customers who bought winter wear (shawls, hoodies) — for the winter campaign.",
		Rules: SegmentRules{TagsAny: []string{"winter"}, OptInOnly: true}},
	{Name: "Dhaka VIPs", Description: "Dhaka customers with ৳20,000+ delivered lifetime value.",
		Rules: SegmentRules{Districts: []string{"Dhaka"}, MinLTVMinor: ptr64(2000000), Lifecycle: []Lifecycle{LifecycleCustomer}}},
	{Name: "Lapsed 90d", Description: "Customers whose last order was more than 90 days ago — win-back list.",
		Rules: SegmentRules{LastOrderBeforeDays: ip(90), MinOrders: ip(1), Lifecycle: []Lifecycle{LifecycleCustomer}}},
}

func ptr64(v int64) *int64 { return &v }

// Seed implements module.Seeder (idempotent: deterministic ids, ON CONFLICT
// DO NOTHING inserts and dedupe keys; a second run changes nothing).
func (m *Module) Seed(ctx context.Context, _ *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}

func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	cfg := s.settings(ctx, tenantID)
	now := s.now()
	day := 24 * time.Hour
	ago := func(days int, hour int) time.Time {
		return now.Add(-time.Duration(days) * day).Truncate(time.Hour).Add(time.Duration(hour%5) * time.Hour)
	}
	contactIDs := map[int]uuid.UUID{}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		// 1. contacts, identities, imported order history, risk
		for _, sc := range seedContacts {
			id, err := s.seedContact(ctx, tx, tenantID, sc, cfg, ago)
			if err != nil {
				return fmt.Errorf("contact %d: %w", sc.n, err)
			}
			contactIDs[sc.n] = id
		}
		if _, _, err := s.st.recomputeStats(ctx, tx, nil, now); err != nil {
			return err
		}
		// 2. pipeline and deals
		p, _, err := s.ensureDefaultPipelineTx(ctx, tx, tenantID, cfg)
		if err != nil {
			return err
		}
		stages := map[string]Stage{}
		for _, st := range p.Stages {
			stages[st.Name] = st
		}
		dealIDs := map[string]uuid.UUID{}
		for _, sd := range seedDeals {
			id, err := s.seedDeal(ctx, tx, tenantID, sd, contactIDs[sd.contact], stages, cfg, ago, now)
			if err != nil {
				return fmt.Errorf("deal %s: %w", sd.key, err)
			}
			dealIDs[sd.key] = id
		}
		// 3. activities
		for _, sa := range seedActivities {
			if err := s.seedActivity(ctx, tx, tenantID, sa, contactIDs, dealIDs, ago, now); err != nil {
				return fmt.Errorf("activity %s: %w", sa.key, err)
			}
		}
		// 4. segments
		for _, in := range seedSegments {
			v, err := validateSegment(in)
			if err != nil {
				return err
			}
			seg := Segment{ID: seedID(tenantID, "segment", v.Name), Name: v.Name, Description: v.Description, Rules: v.Rules,
				CreatedAt: ago(30, 0), UpdatedAt: ago(30, 0)}
			if _, err := s.st.insertSegment(ctx, tx, tenantID, seg); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("crm seed: %w", err)
	}
	return nil
}

func (s *service) seedContact(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sc seedContact, cfg Settings,
	ago func(int, int) time.Time) (uuid.UUID, error) {
	hist, err := parseHistory(sc.history)
	if err != nil {
		return uuid.Nil, err
	}
	first := 7 + sc.n%11 // leads were seen recently
	for _, o := range hist {
		first = max(first, o.daysAgo+3+sc.n%5)
	}
	created := ago(first, sc.n)
	id := seedID(tenantID, "contact", fmt.Sprintf("%02d", sc.n))
	c := s.blankContact(created, cfg.DefaultCurrency)
	c.ID, c.Name, c.Locale, c.SourceChannel, c.Notes = id, sc.name, sc.locale, string(sc.channel), sc.notes
	if sc.kind != "" {
		c.Kind = sc.kind
	}
	c.Lifecycle = sc.lifecycle
	c.Email = sc.email
	if !sc.noPhone {
		s.setPhone(&c, SeedPhone(sc.n))
	}
	if sc.district != "" {
		addrs, err := normalizeAddresses("addresses", []ContactAddress{{Address: contracts.Address{Line1: sc.line1, Area: sc.area,
			District: sc.district, Country: "BD"}, Label: "Home", IsDefault: true}})
		if err != nil {
			return uuid.Nil, err
		}
		if c.Kind == KindCompany {
			addrs[0].Label = "Shop"
		}
		c.Addresses, c.District = addrs, districtOf(addrs)
	}
	tags, err := normalizeTags("tags", sc.tags)
	if err != nil {
		return uuid.Nil, err
	}
	c.Tags = tags
	if sc.optIn {
		c.MarketingOptIn, c.OptedInAt = true, &created
	}
	ex, err := s.st.contactByID(ctx, tx, id, false)
	switch {
	case err == nil:
		_ = ex // already seeded
	case apperr.IsNotFound(err):
		ok, err := s.insertNew(ctx, tx, tenantID, c, contactSource(c.SourceChannel))
		if err != nil {
			return uuid.Nil, err
		}
		if !ok { // the phone exists under another id (pre-existing data): seed around it
			other, err := s.st.contactByPhone(ctx, tx, c.Phone, false)
			if err != nil {
				return uuid.Nil, err
			}
			id = other.ID
		}
	default:
		return uuid.Nil, err
	}

	// identities
	chans := append([]contracts.Channel{sc.channel}, sc.extra...)
	for _, ch := range chans {
		var ext string
		switch ch {
		case contracts.ChannelMessenger:
			ext = seedPSID(sc.n)
		case contracts.ChannelInstagram:
			ext = seedIGSID(sc.n)
		case contracts.ChannelWhatsApp:
			if sc.noPhone {
				continue
			}
			ext = strings.TrimPrefix(SeedPhone(sc.n), "+")
		default:
			continue
		}
		seen := created.Add(time.Duration(sc.n) * time.Minute)
		x := Identity{ID: seedID(tenantID, "identity", string(ch)+":"+ext), ContactID: id, Channel: ch, ExternalID: ext,
			AccountID: "dhaka-threads-" + string(ch), Profile: contracts.Profile{Name: sc.name, Locale: sc.locale},
			LastSeenAt: &seen, CreatedAt: created, UpdatedAt: created}
		if _, err := s.st.insertIdentity(ctx, tx, tenantID, x); err != nil {
			return uuid.Nil, err
		}
	}

	// imported order history (+ timeline rows)
	for i, o := range hist {
		placed := ago(o.daysAgo, sc.n+i)
		num := fmt.Sprintf("DT-H-%02d%02d", sc.n, i+1)
		f := orderFact{OrderID: seedID(tenantID, "order", num), ContactID: id, Number: num, Status: o.status, StatusAt: placed,
			HasTotal: true, TotalMinor: o.total, TotalAt: placed, Currency: cfg.DefaultCurrency, Channel: string(sc.channel),
			PlacedAt: &placed, Source: "import"}
		if o.status == contracts.StatusDelivered {
			d := placed.Add(2 * 24 * time.Hour)
			f.DeliveredAt, f.StatusAt = &d, d
		}
		if err := s.st.writeOrderFact(ctx, tx, tenantID, f, false, placed); err != nil {
			return uuid.Nil, err
		}
		if kind, summary, ok := orderTimeline(o.status, num, o.total, cfg.DefaultCurrency); ok {
			if err := s.timeline(ctx, tx, tenantID, id, kind, summary,
				map[string]any{"order_id": f.OrderID, "number": num, "status": o.status, "total_minor": o.total, "currency": cfg.DefaultCurrency,
					"source": "import"}, f.StatusAt, "seed:"+num+":"+kind); err != nil {
				return uuid.Nil, err
			}
		}
	}

	// latest shield assessment (refusers)
	if sc.risk > 0 && len(hist) > 0 {
		at := ago(hist[len(hist)-1].daysAgo, sc.n).Add(10 * time.Minute)
		decision := "voice_confirm"
		if sc.risk >= 80 {
			decision = "advance_fee"
		}
		cur, err := s.st.contactByID(ctx, tx, id, false)
		if err != nil {
			return uuid.Nil, err
		}
		if cur.Risk == nil {
			if err := s.st.setRisk(ctx, tx, id, sc.risk, decision, at, riskTags(cur.Tags, sc.risk, cfg), at); err != nil {
				return uuid.Nil, err
			}
			if err := s.timeline(ctx, tx, tenantID, id, "risk.assessed", fmt.Sprintf("Shield risk %d/100 → %s", sc.risk,
				strings.ReplaceAll(decision, "_", " ")), map[string]any{"score": sc.risk, "decision": decision}, at,
				fmt.Sprintf("seed:risk:%02d", sc.n)); err != nil {
				return uuid.Nil, err
			}
		}
	}
	return id, nil
}

func (s *service) seedDeal(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sd seedDeal, contactID uuid.UUID, stages map[string]Stage,
	cfg Settings, ago func(int, int) time.Time, now time.Time) (uuid.UUID, error) {
	ref := "seed:deal:" + sd.key
	if d, err := s.st.dealBySourceRef(ctx, tx, ref); err == nil {
		return d.ID, nil
	} else if !apperr.IsNotFound(err) {
		return uuid.Nil, err
	}
	st, ok := stages[sd.stage]
	if !ok {
		return uuid.Nil, fmt.Errorf("unknown stage %q", sd.stage)
	}
	c, err := s.st.contactByID(ctx, tx, contactID, false)
	if err != nil {
		return uuid.Nil, err
	}
	created, entered := ago(sd.daysAgo, len(sd.key)), ago(sd.stageDays, len(sd.key)+1)
	src := sd.source
	if src.Kind == "" {
		src = DealSource{Kind: "manual"}
	}
	d := Deal{ID: seedID(tenantID, "deal", sd.key), ContactID: contactID, PipelineID: st.PipelineID, StageID: st.ID, StageName: st.Name,
		Probability: st.Probability, Title: sd.title, ValueMinor: sd.valueTaka * 100, Currency: cfg.DefaultCurrency, Source: src,
		SourceRef: ref, Status: statusForStage(st), LostReason: sd.lost, StageEnteredAt: entered, Version: 1, CreatedAt: created,
		UpdatedAt: entered, Contact: &ContactRef{ID: contactID, Name: c.Name, Phone: c.Phone}}
	if sd.closeIn > 0 {
		e := now.Add(time.Duration(sd.closeIn) * 24 * time.Hour).Format("2006-01-02")
		d.ExpectedClose = &e
	}
	if d.Status != DealOpen {
		d.ClosedAt = &entered
	}
	inserted, err := s.st.insertDeal(ctx, tx, tenantID, d)
	if err != nil || !inserted {
		return d.ID, err
	}
	if err := s.st.insertStageHistory(ctx, tx, tenantID, seedID(tenantID, "deal-history", sd.key), d.ID, nil, st.ID, "seed", entered); err != nil {
		return uuid.Nil, err
	}
	data := dealEventData{DealID: d.ID, ContactID: contactID, PipelineID: d.PipelineID, StageID: d.StageID, Status: d.Status,
		ValueMinor: d.ValueMinor, Currency: d.Currency}
	if _, err := s.publish(ctx, tx, tenantID, EventDealCreated, d.ID.String(), data); err != nil {
		return uuid.Nil, err
	}
	kind, summary := "deal.created", "Deal created: "+d.Title
	switch d.Status {
	case DealWon:
		if _, err := s.publish(ctx, tx, tenantID, EventDealWon, d.ID.String(), data); err != nil {
			return uuid.Nil, err
		}
		kind, summary = "deal.won", "Deal won: "+d.Title
	case DealLost:
		if _, err := s.publish(ctx, tx, tenantID, EventDealLost, d.ID.String(), data); err != nil {
			return uuid.Nil, err
		}
		kind, summary = "deal.lost", "Deal lost: "+d.Title
	}
	if err := s.timeline(ctx, tx, tenantID, contactID, kind, summary, map[string]any{"deal_id": d.ID, "stage": st.Name,
		"value_minor": d.ValueMinor, "currency": d.Currency}, entered, "seed:"+ref); err != nil {
		return uuid.Nil, err
	}
	return d.ID, s.scheduleStaleCheck(ctx, tx, d, cfg)
}

func (s *service) seedActivity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sa seedActivity, contacts map[int]uuid.UUID,
	deals map[string]uuid.UUID, ago func(int, int) time.Time, now time.Time) error {
	cid := contacts[sa.contact]
	created := ago(sa.daysAgo, len(sa.key)+sa.contact)
	x := Activity{ID: seedID(tenantID, "activity", sa.key), Type: sa.typ, Subject: sa.subject, Body: sa.body, ContactID: &cid,
		SourceRef: "seed:activity:" + sa.key, CreatedAt: created, UpdatedAt: created}
	if sa.deal != "" {
		did := deals[sa.deal]
		x.DealID = &did
	}
	if sa.dueIn != nil {
		due := clockDay(now, *sa.dueIn)
		x.DueAt = &due
	}
	switch {
	case sa.doneDays != nil:
		d := now.Add(-time.Duration(*sa.doneDays) * 24 * time.Hour)
		x.DoneAt = &d
	case sa.typ != ActivityTask && sa.typ != ActivityMeeting:
		x.DoneAt = &created
	}
	inserted, err := s.st.insertActivity(ctx, tx, tenantID, x)
	if err != nil || !inserted || x.DealID == nil {
		return err
	}
	return s.st.touchDealActivity(ctx, tx, *x.DealID, created)
}

// clockDay returns 17:00 Asia/Dhaka, days from now (tasks are due end of
// business).
func clockDay(now time.Time, days int) time.Time {
	d := now.In(clock.Dhaka).AddDate(0, 0, days)
	return time.Date(d.Year(), d.Month(), d.Day(), 17, 0, 0, 0, clock.Dhaka).UTC()
}
