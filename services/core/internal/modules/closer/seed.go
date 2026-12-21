package closer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Demo data for "Dhaka Threads Ltd." (closer runs after crm, stock, sales and
// checkout, so it sees their seeded data through ports only):
//
//   - customers are crm's demo contacts (crm.md §4.1), resolved through
//     Contacts.UpsertByChannelIdentity with crm's coordination keys: Messenger
//     PSID "24"+14 digits (7310000000 + n·7919), Instagram IGSID "17841"+11
//     digits (40000000000 + n·104729), WhatsApp wa_id = phone digits of
//     "+880"+op+"115000"+NN (op cycles 17 18 19 15 16 13); channel account
//     ids "dhaka-threads-<channel>";
//   - products are stock's demo catalog by chat code (A2 Fleece Hoodie, A6 Eid
//     Cotton Panjabi, A11 Jamdani, A15 Jersey Hijab, A21 Raincoat, ...); every
//     price in a transcript comes from Catalog.QuotePrice at seed time;
//   - "ordered" transcripts are written from the contact's latest order seeded
//     by sales (Orders.ListOrdersByContact), so item, total and number match;
//   - conversation / message ids are uuid.NewSHA1(closerSeedNS, "<tenant>:<kind>:<key>").
//
// Idempotent: a conversation that already exists (channel, account, thread) is
// left untouched; quick replies and the broadcast draft upsert by natural key;
// past-buyer rows upsert by (order, product). Seeding publishes no events.

var closerSeedNS = uuid.MustParse("c105e7ed-5eed-5a11-8c10-5e0000000001")

func closerSeedID(tid uuid.UUID, kind, key string) uuid.UUID {
	return uuid.NewSHA1(closerSeedNS, []byte(fmt.Sprintf("%s:%s:%s", tid, kind, key)))
}

var seedOperators = []string{"17", "18", "19", "15", "16", "13"}

func seedContactPhone(n int) string {
	return fmt.Sprintf("+880%s115000%02d", seedOperators[(n-1)%len(seedOperators)], n)
}

func seedExternalID(ch string, n int) string {
	switch ch {
	case string(contracts.ChannelMessenger):
		return fmt.Sprintf("24%014d", 7310000000+n*7919)
	case string(contracts.ChannelInstagram):
		return fmt.Sprintf("17841%011d", 40000000000+n*104729)
	}
	return strings.TrimPrefix(seedContactPhone(n), "+")
}

func seedAccountID(ch string) string { return "dhaka-threads-" + ch }

// seedLine is one transcript message. Placeholders: {p:CODE} price, {opts:CODE}
// variant options, {item} {qty} {total} {order} {status} from the linked order,
// {link} checkout link, {picks} greeting picks, {name} first name.
type seedLine struct {
	from      string // c customer | a ai | h human
	text      string
	intent    string
	conf      float64
	typ       string // audio | image (customer media)
	flags     []string
	min       int // minutes after the conversation started
	quick     bool
	payload   string
	orderOnly bool // only when an order was found
	noOrder   bool // only when no order was found
	sentiment string
}

type seedCart struct {
	code, size, color string
	qty               int
}

type seedConv struct {
	key        string
	n          int // crm demo contact number
	name       string
	channel    string
	lang       string
	agoMin     int
	status     string
	stage      string
	outcome    string
	handoff    string
	referral   map[string]any
	linkOrder  bool
	checkout   bool
	cart       []seedCart
	focus      string
	awaiting   string
	lines      []seedLine
	unreadLast int // trailing customer messages left unread
}

func seedConversations() []seedConv {
	const (
		ms = "messenger"
		ig = "instagram"
		wa = "whatsapp"
		bn = brain.LangBengali
		en = brain.LangEnglish
		bl = brain.LangBanglish
	)
	return []seedConv{
		{key: "c01-nadia", n: 9, name: "Nadia Islam", channel: ig, lang: en, agoMin: 2 * 24 * 60, status: StatusClosed, stage: StageOrdered,
			outcome: "ordered", linkOrder: true, lines: []seedLine{
				{from: "c", text: "Hi! I saw your new post. Is the {item} still available?", intent: brain.IntentAvailability, conf: 0.92, min: 0},
				{from: "a", text: "Hi Nadia! Yes, the {item} is available 😊 Shall I place an order for you? I have your Bashundhara address from your last order.", min: 1},
				{from: "c", text: "Yes please, same address as last time.", intent: brain.IntentOrderIntent, conf: 0.9, min: 4},
				{from: "a", text: "Here's your order summary:\n• {item} × {qty}\nTotal (incl. delivery): {total}, cash on delivery.\nShall I confirm?", quick: true, min: 5},
				{from: "c", text: "Confirm ✓", payload: PayloadConfirmOrder, intent: brain.IntentConfirmOrder, conf: 0.99, min: 7},
				// "confirmed" only at ready_for_dispatch (D-796, BUG-0821): the customer's yes is received (BUG-1037)
				{from: "a", text: "Thank you, Nadia! We've received your order {order} ✅ We'll confirm it after a quick check and message you as soon as it's dispatched.", min: 7, orderOnly: true},
				{from: "a", text: "Thank you! Our team will confirm your order shortly.", min: 7, noOrder: true},
				{from: "c", text: "Thank you so much! 💐", intent: brain.IntentSmalltalk, conf: 0.93, min: 9},
				{from: "a", text: "You're welcome! Enjoy the wedding 💛", min: 9},
			}},
		{key: "c02-sumaiya", n: 15, name: "Sumaiya Rahman", channel: ms, lang: bl, agoMin: 20 * 60, status: StatusOpen, stage: StageAwaitingConfirmation,
			referral: map[string]any{"source": "ADS", "type": "OPEN_THREAD", "ad_id": "dt-ad-02", "campaign_id": "dt-winter-collection",
				"headline": "Winter Collection 2026 — Fleece Hoodies"},
			cart: []seedCart{{code: "A2", size: "M", color: "Black", qty: 1}}, focus: "A2", awaiting: "confirmation", lines: []seedLine{
				{from: "c", text: "Ei hoodie ta koto?", intent: brain.IntentPriceInquiry, conf: 0.88, min: 0},
				{from: "a", text: "Assalamu alaikum Sumaiya apu! Fleece Hoodie (A2) er dam {p:A2}. {opts:A2} — kon ta niben?", min: 1},
				{from: "c", text: "M size, black. 1 ta dien", intent: brain.IntentOrderIntent, conf: 0.9, min: 6},
				{from: "a", text: "Thik ache! Fleece Hoodie — M / Black × 1, {p:A2} + delivery charge, cash on delivery. Apnar Mohammadpur er thikanay pathabo. Confirm korbo?", quick: true, min: 7},
			}},
		{key: "c03-mehjabin", n: 21, name: "Mehjabin Nahar", channel: wa, lang: bn, agoMin: 3 * 60, status: StatusOpen, stage: StageCollecting,
			referral: map[string]any{"source": "ad", "type": "ad", "ad_id": "dt-ad-05", "campaign_id": "dt-hijab-ctwa",
				"headline": "হিজাব কালেকশন — WhatsApp এ অর্ডার করুন", "ctwa_clid": "ARAkLk2seedDemoClid"},
			cart: []seedCart{{code: "A15", qty: 2}}, focus: "A15", awaiting: "address", lines: []seedLine{
				{from: "c", text: "আসসালামু আলাইকুম, জার্সি হিজাবটা কত?", intent: brain.IntentPriceInquiry, conf: 0.9, min: 0},
				{from: "a", text: "ওয়ালাইকুম আসসালাম! জার্সি হিজাব (A15) এর দাম {p:A15}। কয়টা নিবেন?", min: 1},
				{from: "c", text: "২টা নিব", intent: brain.IntentOrderIntent, conf: 0.87, min: 3},
				{from: "a", text: "জি অবশ্যই! ২টা জার্সি হিজাব। ডেলিভারির জন্য আপনার পুরো ঠিকানা (বাসা, রোড, এলাকা, জেলা) দিন প্লিজ।", min: 3},
			}},
		{key: "c04-jasim", n: 14, name: "মোঃ জসিম উদ্দিন", channel: ms, lang: bn, agoMin: 5 * 60, status: StatusOpen, stage: StageHandoff,
			handoff: HandoffComplaint, unreadLast: 2, lines: []seedLine{
				{from: "c", text: "আমার অর্ডার এখনো আসেনি, ৫ দিন হয়ে গেল", intent: brain.IntentOrderStatus, conf: 0.82, min: 0},
				{from: "a", text: "দুঃখিত অপেক্ষার জন্য 🙏 আপনার অর্ডার নম্বরটা দিবেন? আমি এখনই স্ট্যাটাস দেখে দিচ্ছি।", min: 1},
				{from: "c", text: "এভাবে ব্যবসা করেন? খুবই বাজে সার্ভিস, আর কত দিন লাগবে?", intent: brain.IntentComplaint, conf: 0.91, sentiment: "negative", min: 4},
				{from: "a", text: "আমি সত্যিই দুঃখিত 🙏 আপনার বিষয়টি আমাদের টিমের একজন সদস্যকে দিয়েছি — উনি খুব শীঘ্রই আপনাকে উত্তর দিবেন।", min: 4},
				{from: "c", text: "তাড়াতাড়ি জানাবেন", intent: brain.IntentSmalltalk, conf: 0.6, min: 30},
				{from: "c", text: "হ্যালো?", intent: brain.IntentGreeting, conf: 0.7, min: 95},
			}},
		{key: "c05-imran", n: 12, name: "Imran Kabir", channel: wa, lang: bl, agoMin: 26 * 60, status: StatusOpen, stage: StageQuoting,
			focus: "A6", lines: []seedLine{
				{from: "c", text: "Eid cotton panjabi er price koto? A6", intent: brain.IntentPriceInquiry, conf: 0.95, min: 0},
				{from: "a", text: "Eid Cotton Panjabi (A6) er dam {p:A6}. Apnar kon size lagbe?", min: 1},
				{from: "c", text: "Ki ki size ar color ache?", intent: brain.IntentProductInquiry, conf: 0.78, min: 5},
				{from: "a", text: "A6 te {opts:A6}. Pochondo moto option ta janan, order kore dichchi.", min: 5},
			}},
		{key: "c06-lamia", n: 17, name: "Lamia Haque", channel: ig, lang: en, agoMin: 7 * 60, status: StatusOpen, stage: StageCheckoutSent,
			checkout: true, cart: []seedCart{{code: "A11", qty: 1}}, focus: "A11", lines: []seedLine{
				{from: "c", text: "Hello, do you have the Puja Special Jamdani Saree?", intent: brain.IntentProductInquiry, conf: 0.93, min: 0},
				{from: "a", text: "Hi Lamia! Yes — the Puja Special Jamdani Saree (A11) is available at {p:A11}. Would you like to order one?", min: 1},
				{from: "c", text: "Yes, I want to order one", intent: brain.IntentOrderIntent, conf: 0.9, min: 3},
				{from: "a", text: "Here's your secure checkout link with the saree in your cart — your Dhanmondi address is prefilled and you pay cash on delivery: {link}", min: 3},
			}},
		{key: "c07-riyad", n: 22, name: "Riyad Mahmud", channel: ig, lang: bl, agoMin: 40, status: StatusOpen, stage: StageQuoting,
			focus: "A3", lines: []seedLine{
				{from: "c", text: "Hi bhai", intent: brain.IntentGreeting, conf: 0.95, min: 0},
				{from: "a", text: "Hello Riyad! Ami Dhaka Threads er assistant 😊 Ki khujchen bolun! {picks}", min: 0},
				{from: "c", text: "Puffer jacket er dam koto?", intent: brain.IntentPriceInquiry, conf: 0.86, min: 3},
				{from: "a", text: "Puffer Jacket (A3) er dam {p:A3}. {opts:A3} — kon ta pochondo?", min: 3},
			}},
		{key: "c08-ruma", n: 11, name: "Ruma Begum", channel: ms, lang: bn, agoMin: 4 * 24 * 60, status: StatusClosed, stage: StageOrdered,
			outcome: "ordered", linkOrder: true, lines: []seedLine{
				{from: "c", text: "আসসালামু আলাইকুম, {item} কি পাওয়া যাবে?", intent: brain.IntentAvailability, conf: 0.9, min: 0},
				{from: "a", text: "ওয়ালাইকুম আসসালাম রুমা আপু! জি, {item} স্টকে আছে। অর্ডার করবেন?", min: 1},
				{from: "c", text: "জি, আগের ঠিকানাতেই দিন।", intent: brain.IntentOrderIntent, conf: 0.9, min: 4},
				{from: "a", text: "অর্ডার সামারি:\n• {item} × {qty}\nমোট (ডেলিভারি সহ): {total}, ক্যাশ অন ডেলিভারি।\nকনফার্ম করবো?", quick: true, min: 5},
				{from: "c", text: "কনফার্ম ✓", payload: PayloadConfirmOrder, intent: brain.IntentConfirmOrder, conf: 0.99, min: 6},
				{from: "a", text: "আপনার অর্ডার {order} পেয়েছি ✅ ছোট একটি যাচাইয়ের পর কনফার্ম করে জানিয়ে দেব। ধন্যবাদ!", min: 6, orderOnly: true},
				{from: "a", text: "ধন্যবাদ! আমাদের টিম শীঘ্রই অর্ডারটি কনফার্ম করবে।", min: 6, noOrder: true},
			}},
		{key: "c09-zahid", n: 20, name: "Zahid Hasan", channel: wa, lang: en, agoMin: 30 * 60, status: StatusClosed, stage: StageQuoting,
			outcome: "abandoned", focus: "A8", lines: []seedLine{
				{from: "c", text: "Do you have the Wedding Sherwani (A8)? What sizes?", intent: brain.IntentAvailability, conf: 0.94, min: 0},
				{from: "a", text: "Hi Zahid! Yes, the Wedding Sherwani (A8) is available at {p:A8} — {opts:A8}. Which one would you like?", min: 1},
				{from: "c", text: "Let me check with my family and get back to you", intent: brain.IntentSmalltalk, conf: 0.88, min: 6},
				{from: "a", text: "Of course! Just reply here whenever you're ready 😊", min: 6},
			}},
		{key: "c14-rafiul", n: 18, name: "Rafiul Karim", channel: ms, lang: bl, agoMin: 9 * 60, status: StatusClosed, stage: StageSupport,
			outcome: "resolved", linkOrder: true, lines: []seedLine{
				{from: "c", text: "Bhai amar order er ki obostha?", intent: brain.IntentOrderStatus, conf: 0.94, min: 0},
				{from: "a", text: "Rafiul bhai, apnar order {order} {status}. Total {total}, cash on delivery.", min: 1, orderOnly: true},
				{from: "a", text: "Rafiul bhai, order number ta diben? Ekhoni check kore janacchi.", min: 1, noOrder: true},
				{from: "c", text: "Ok thanks bhai", intent: brain.IntentSmalltalk, conf: 0.9, min: 3},
				{from: "a", text: "Apnake o dhonnobad! Ar kichu lagle janaben 😊", min: 3},
			}},
		{key: "c10-rasel", n: 30, name: "Rasel Ahmed", channel: ms, lang: bl, agoMin: 2 * 60, status: StatusOpen, stage: StageQuoting,
			focus: "A21", lines: []seedLine{
				{from: "c", typ: TypeAudio, flags: []string{FlagSTTUnavailable}, min: 0},
				{from: "a", text: voiceAskToType(bl), min: 0},
				{from: "c", text: "Raincoat ache? A21", intent: brain.IntentAvailability, conf: 0.93, min: 2},
				{from: "a", text: "Ji, Monsoon Raincoat (A21) ache — {p:A21}. {opts:A21} — kon ta lagbe?", min: 2},
			}},
		{key: "c11-puja", n: 23, name: "Puja Saha", channel: ms, lang: bn, agoMin: 50, status: StatusPending, stage: StageBrowsing,
			lines: []seedLine{
				{from: "c", typ: TypeImage, flags: []string{FlagImageUnmatched}, min: 0},
				{from: "a", text: imageAskCode(bn), min: 0},
			}},
		{key: "c12-asif", n: 24, name: "Asif Iqbal", channel: wa, lang: bl, agoMin: 20 * 60, status: StatusPending, stage: StageHandoff,
			handoff: HandoffPolicy, lines: []seedLine{
				{from: "c", text: "Assalamu alaikum. Ami Sylhet e shop chalai. 50 pcs panjabi wholesale nite chai, rate koto?", intent: brain.IntentPriceInquiry, conf: 0.74, min: 0},
				{from: "a", text: "Walaikum assalam Asif bhai! Wholesale order er jonno amader sales team apnar sathe kotha bolbe — ektu opekkha korun 🙏", min: 1},
				{from: "h", text: "Asif bhai, ami Rakib, Dhaka Threads sales theke. 50+ pcs e special rate dite parbo — kon design gula lagbe janale catalog pathai.", min: 25},
			}},
		{key: "c13-noman", n: 32, name: "Noman Siddique", channel: ig, lang: en, agoMin: 3 * 24 * 60, status: StatusClosed, stage: StageBrowsing,
			outcome: "resolved", lines: []seedLine{
				{from: "c", text: "Do you deliver to Chattogram? Is cash on delivery available?", intent: brain.IntentProductInquiry, conf: 0.72, min: 0},
				{from: "a", text: "Yes! We deliver all over Bangladesh with cash on delivery 🚚 The delivery charge for your area is shown before you confirm an order.", min: 1},
				{from: "c", text: "Perfect, thanks!", intent: brain.IntentSmalltalk, conf: 0.93, min: 3},
				{from: "a", text: "Anytime, Noman! 😊", min: 3},
			}},
	}
}

var seedQuickReplies = []QuickReply{
	{Shortcut: "greet", Title: "Greeting", Language: "banglish", Tags: []string{"greeting"},
		Body: "Assalamu alaikum! Dhaka Threads e apnake shagotom 😊 Kivabe help korte pari?"},
	{Shortcut: "delivery", Title: "Delivery time & charge", Language: "banglish", Tags: []string{"delivery"},
		Body: "Dhakar bhitore 1–2 din, Dhakar baire 3–5 din e delivery hoy. Delivery charge order confirm korar age dekhte paben. Cash on delivery available."},
	{Shortcut: "delivery-bn", Title: "ডেলিভারি সময়", Language: "bn", Tags: []string{"delivery"},
		Body: "ঢাকার ভিতরে ১–২ দিন, ঢাকার বাইরে ৩–৫ দিনে ডেলিভারি হয়। ক্যাশ অন ডেলিভারি সুবিধা আছে।"},
	{Shortcut: "size", Title: "Size guide", Language: "en", Tags: []string{"size"},
		Body: "Size guide (chest): M 38\", L 40\", XL 42\", XXL 44\". Tell me your usual size and I'll match it for you."},
	{Shortcut: "exchange", Title: "Exchange policy", Language: "banglish", Tags: []string{"policy"},
		Body: "Product hate pawar 3 diner moddhe size exchange kora jay (tag shoho, unused obosthay). Exchange er delivery charge customer bohon korben."},
	{Shortcut: "cod", Title: "Cash on delivery", Language: "banglish", Tags: []string{"payment"},
		Body: "Amra shara Bangladesh e cash on delivery dei — parcel hate peye check kore taka diben."},
	{Shortcut: "address", Title: "Ask for address", Language: "banglish", Tags: []string{"order"},
		Body: "Order confirm korte apnar naam, phone number ar purno thikana (bari, road, elaka, jela) din please."},
	{Shortcut: "wholesale", Title: "Wholesale enquiry", Language: "banglish", Tags: []string{"wholesale"},
		Body: "Wholesale (50+ pcs) rate er jonno amader sales team apnake call korbe. Apnar phone number ta din please."},
	{Shortcut: "thanks", Title: "Thank you", Language: "en", Tags: []string{"closing"},
		Body: "Thank you for shopping with Dhaka Threads! 💛"},
}

type seedProduct struct {
	p        contracts.Product
	q        contracts.Quote
	variants []contracts.Product
}

type seeder struct {
	s        *service
	tid      uuid.UUID
	now      time.Time
	cfg      Settings
	products map[string]*seedProduct
}

func (sd *seeder) product(ctx context.Context, code string) (*seedProduct, error) {
	if p, ok := sd.products[code]; ok {
		return p, nil
	}
	cat, err := sd.s.catalog()
	if err != nil {
		return nil, err
	}
	p, err := cat.GetProductByCode(ctx, sd.tid, code)
	if err != nil {
		return nil, err
	}
	q, err := cat.QuotePrice(ctx, sd.tid, p.ID, sd.now)
	if err != nil {
		return nil, err
	}
	sp := &seedProduct{p: p, q: q}
	if p.VariantCount > 0 {
		sp.variants, _ = cat.ListVariants(ctx, sd.tid, p.ID)
	}
	sd.products[code] = sp
	return sp, nil
}

func optionsText(lang string, variants []contracts.Product) string {
	sizes, colors := variantOptions(variants)
	var parts []string
	if len(sizes) > 0 {
		parts = append(parts, phrase(lang, "সাইজ: ", "Size: ", "sizes ")+strings.Join(sizes, ", "))
	}
	if len(colors) > 0 {
		parts = append(parts, phrase(lang, "কালার: ", "Color: ", "colours ")+strings.Join(colors, ", "))
	}
	if len(parts) == 0 {
		return phrase(lang, "এক সাইজ", "Ek size", "one size")
	}
	return strings.Join(parts, "; ")
}

// readableStatus is a linked order's status as the agent says it ("apnar order {order} {status}"). An order is
// confirmed only at ready_for_dispatch (D-796, BUG-0821): before that it is received, in the brain's words for each
// status (reply.py _STATUS_TEXT; BUG-1037).
func readableStatus(lang string, st contracts.OrderStatus) string {
	switch st {
	case contracts.StatusPendingVerification:
		return phrase(lang, "পেয়েছি, যাচাই করা হচ্ছে", "peyechi, verify kora hocche", "received and being verified")
	case contracts.StatusVoiceConfirming:
		return phrase(lang, "পেয়েছি, কনফার্মেশন কলের অপেক্ষায় আছে", "peyechi, confirmation call er opekkhay ache", "received and waiting for your confirmation call")
	case contracts.StatusAdvanceRequired:
		return phrase(lang, "পেয়েছি, পাঠানোর আগে অগ্রিম পেমেন্ট প্রয়োজন", "peyechi, pathanor age advance payment lagbe", "received; it needs an advance payment before dispatch")
	case contracts.StatusReadyForDispatch:
		return phrase(lang, "প্যাক করা হয়েছে, শীঘ্রই পাঠানো হবে", "pack kora hoyeche, shighroi pathano hobe", "packed and ready for dispatch")
	case contracts.StatusDispatched:
		return phrase(lang, "কুরিয়ারে পাঠানো হয়েছে", "courier e pathano hoyeche", "on its way with the courier")
	case contracts.StatusDelivered:
		return phrase(lang, "ডেলিভারি হয়ে গেছে", "delivery hoye geche", "delivered")
	}
	return strings.ReplaceAll(string(st), "_", " ")
}

// seed writes the demo inbox. Every step is idempotent.
func (s *service) seed(ctx context.Context, tid uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System("seed"))
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	sd := &seeder{s: s, tid: tid, now: s.now(), cfg: cfg, products: map[string]*seedProduct{}}
	if err := sd.accounts(ctx); err != nil {
		return err
	}
	if err := sd.quickReplies(ctx); err != nil {
		return err
	}
	for _, c := range seedConversations() {
		if err := sd.conversation(ctx, c); err != nil {
			s.d.Log.Warn("closer: seed conversation skipped", "key", c.key, "err", err)
		}
	}
	if err := sd.purchases(ctx); err != nil {
		s.d.Log.Warn("closer: seed past buyers", "err", err)
	}
	return sd.broadcastDraft(ctx)
}

func (sd *seeder) accounts(ctx context.Context) error {
	names := map[string]string{"messenger": "Dhaka Threads (Facebook Page)", "instagram": "@dhakathreads", "whatsapp": "Dhaka Threads WhatsApp"}
	return sd.s.d.DB.InTenantTx(ctx, sd.tid, func(tx pgx.Tx) error {
		for _, ch := range messagingChannels {
			if _, ok, err := sd.s.st.accountByRef(ctx, tx, ch, seedAccountID(ch)); err != nil || ok {
				if err != nil {
					return err
				}
				continue
			}
			_, err := sd.s.st.upsertAccount(ctx, tx, sd.tid, ChannelAccount{ID: closerSeedID(sd.tid, "account", ch), Channel: ch,
				AccountID: seedAccountID(ch), Name: names[ch], CreatedAt: sd.now}, tokenHash(sd.cfg.MetaVerifyToken))
			if apperr409(err) { // the demo account id is routed to another workspace in this database: skip
				continue
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (sd *seeder) quickReplies(ctx context.Context) error {
	return sd.s.d.DB.InTenantTx(ctx, sd.tid, func(tx pgx.Tx) error {
		for _, q := range seedQuickReplies {
			q.ID = closerSeedID(sd.tid, "quick_reply", q.Shortcut)
			q.CreatedBy, q.CreatedAt = "system:seed", sd.now
			if _, err := sd.s.st.insertQuickReply(ctx, tx, sd.tid, q, true); err != nil {
				return err
			}
		}
		return nil
	})
}

func (sd *seeder) conversation(ctx context.Context, sc seedConv) error {
	s := sd.s
	thread := seedExternalID(sc.channel, sc.n)
	account := seedAccountID(sc.channel)
	exists := false
	if err := s.d.DB.InTenantReadTx(ctx, sd.tid, func(tx pgx.Tx) error {
		_, ok, err := s.st.findConversation(ctx, tx, sc.channel, account, thread, false)
		exists = ok
		return err
	}); err != nil || exists {
		return err
	}
	cp, ok := s.contacts()
	if !ok {
		return fmt.Errorf("contacts port unavailable")
	}
	ct, err := cp.UpsertByChannelIdentity(ctx, sd.tid, contracts.Channel(sc.channel), thread,
		contracts.Profile{Name: sc.name, AccountID: account})
	if err != nil {
		return err
	}
	contactID := ct.ID
	convID := closerSeedID(sd.tid, "conversation", sc.key)
	start := sd.now.Add(-time.Duration(sc.agoMin) * time.Minute)

	// linked order (ordered / status transcripts)
	var order *contracts.OrderSnapshot
	if sc.linkOrder {
		if o, err := s.orders(); err == nil {
			if list, err := o.ListOrdersByContact(ctx, sd.tid, contactID, 10); err == nil {
				for i := range list {
					st := list[i].Status
					if st != contracts.StatusDraft && st != contracts.StatusCancelled && st != contracts.StatusRefused &&
						st != contracts.StatusReturned && len(list[i].Lines) > 0 {
						order = &list[i]
						break
					}
				}
			}
		}
	}
	// checkout link for the checkout_sent transcript
	link := ""
	conv := Conversation{ID: convID, ContactID: &contactID, Channel: sc.channel, AccountID: account, ExternalThreadID: thread,
		CustomerName: sc.name, Status: sc.status, Autopilot: sc.handoff == "", Stage: sc.stage, Source: SourceOrganic, Language: sc.lang,
		CreatedAt: start}
	if sc.referral != nil {
		conv.AdReferral = map[string]any{}
		for k, v := range sc.referral {
			conv.AdReferral[k] = v
		}
		conv.AdReferral["at"] = start
		conv.Source = SourceAd
	}
	cx := &conv.Context
	cx.Name = ct.Name
	cx.Phone = ct.Phone
	if ct.DefaultAddress != nil && !ct.DefaultAddress.IsZero() {
		a := *ct.DefaultAddress
		cx.Address = &a
	}
	if sc.awaiting == "address" {
		cx.Address = nil
	}
	for _, line := range sc.cart {
		sp, err := sd.product(ctx, line.code)
		if err != nil {
			return fmt.Errorf("product %s: %w", line.code, err)
		}
		cl := CartLine{ProductID: sp.p.ID, SKU: sp.p.SKU, Code: productCode(sp.p), Name: sp.p.Name, Qty: max(line.qty, 1), QtyGiven: line.qty > 0,
			UnitPriceMinor: sp.q.Price.Minor, Currency: sp.q.Price.Currency, Rule: sp.q.Rule}
		if len(sp.variants) > 0 {
			cl.Sizes, cl.Colors = variantOptions(sp.variants)
			if m := matchVariant(sp.variants, line.size, line.color); len(m) == 1 && (line.size != "" || line.color != "") {
				vid := m[0].ID
				cl.VariantID, cl.SKU = &vid, m[0].SKU
				cl.Size, cl.Color = m[0].Attributes["size"], firstNonEmpty(m[0].Attributes["color"], m[0].Attributes["colour"])
			}
		}
		cx.Cart = append(cx.Cart, cl)
	}
	if sc.focus != "" {
		if sp, err := sd.product(ctx, sc.focus); err == nil {
			id := sp.p.ID
			cx.FocusProductID = &id
			cx.Candidates = []Candidate{{ProductID: sp.p.ID, SKU: sp.p.SKU, Code: productCode(sp.p), Name: sp.p.Name,
				PriceMinor: sp.q.Price.Minor, Currency: sp.q.Price.Currency}}
		}
	}
	if sc.checkout {
		if l, err := s.links(); err == nil && len(cx.Cart) > 0 {
			var cart []contracts.CartLine
			for _, cl := range cx.Cart {
				cart = append(cart, contracts.CartLine{ProductID: cl.SellableID(), Qty: qty.Int(int64(cl.Qty))})
			}
			url, _, err := l.IssueOrderLink(ctx, sd.tid, contracts.LinkInput{Purpose: contracts.LinkCheckout, ContactID: &contactID,
				Channel: contracts.Channel(sc.channel), ConversationID: convID.String(), Cart: cart})
			if err == nil {
				link = url
			}
		}
		if link == "" { // no checkout module: the transcript stops at the quote
			sc.stage, sc.lines = StageQuoting, sc.lines[:2]
			conv.Stage = StageQuoting
		} else {
			at := start.Add(3 * time.Minute)
			cx.CheckoutURL, cx.CheckoutSentAt, cx.CheckoutCartKey = link, &at, cartKey(cx.Cart)
		}
	}
	if sc.linkOrder && sc.stage == StageOrdered {
		if order != nil {
			id := order.ID
			conv.OrderID, cx.OrderID, cx.OrderNumber = &id, &id, order.Number
		} else { // no order history for this contact: the conversation is still waiting for the confirmation
			conv.Stage, conv.Status, sc.outcome = StageAwaitingConfirmation, StatusOpen, ""
		}
	}
	cx.Awaiting = sc.awaiting
	if sc.handoff != "" {
		reason := sc.handoff
		conv.HandoffReason = &reason
		conv.Autopilot = false
	}
	if sc.outcome != "" && conv.Status == StatusClosed {
		o := sc.outcome
		conv.Outcome = &o
	}

	// render the transcript
	repl := func(text string) (string, error) {
		for {
			i := strings.Index(text, "{p:")
			if i < 0 {
				break
			}
			j := strings.Index(text[i:], "}")
			code := text[i+3 : i+j]
			sp, err := sd.product(ctx, code)
			if err != nil {
				return "", fmt.Errorf("product %s: %w", code, err)
			}
			text = text[:i] + formatMoney(sp.q.Price.Minor, sp.q.Price.Currency) + text[i+j+1:]
		}
		for {
			i := strings.Index(text, "{opts:")
			if i < 0 {
				break
			}
			j := strings.Index(text[i:], "}")
			code := text[i+6 : i+j]
			sp, err := sd.product(ctx, code)
			if err != nil {
				return "", fmt.Errorf("product %s: %w", code, err)
			}
			text = text[:i] + optionsText(sc.lang, sp.variants) + text[i+j+1:]
		}
		if strings.Contains(text, "{picks}") {
			text = strings.TrimSpace(strings.ReplaceAll(text, "{picks}", picksLine(sc.lang, s.picks(ctx, sd.tid, 3, sd.now, sc.lang))))
		}
		if order != nil {
			item, n := order.Lines[0].Name, order.Lines[0].Qty.Whole()
			text = strings.NewReplacer("{item}", item, "{qty}", fmt.Sprint(n), "{total}", formatMoney(order.Totals.Total.Minor, order.Currency),
				"{order}", order.Number, "{status}", readableStatus(sc.lang, order.Status)).Replace(text)
		} else {
			text = strings.NewReplacer("{item}", phrase(sc.lang, "এই প্রোডাক্টটি", "ei product ta", "this item"), "{qty}", "1").Replace(text)
		}
		return strings.ReplaceAll(text, "{link}", link), nil
	}
	var msgs []Message
	var lastIn *uuid.UUID
	aiTurns := 0
	for i, l := range sc.lines {
		if (l.orderOnly && order == nil) || (l.noOrder && order != nil) {
			continue
		}
		if strings.Contains(l.text, "{total}") && order == nil {
			continue
		}
		text, err := repl(l.text)
		if err != nil {
			return err
		}
		at := start.Add(time.Duration(l.min)*time.Minute + time.Duration(i)*time.Second)
		m := Message{ID: closerSeedID(sd.tid, "message", fmt.Sprintf("%s:%d", sc.key, i)), ConversationID: convID, Channel: sc.channel,
			Body: text, Flags: l.flags, CreatedAt: at}
		switch l.from {
		case "c":
			pid := fmt.Sprintf("seed:%s:%d", sc.key, i)
			m.Direction, m.Sender, m.Status, m.Type, m.ProviderMessageID, m.Provider = DirIn, SenderCustomer, MsgReceived, TypeText, &pid, strPtr(sc.channel)
			if l.typ != "" {
				m.Type = l.typ
				m.Attachments = []Attachment{{Type: l.typ, ID: "seed-media-" + sc.key}}
			}
			if l.payload != "" {
				m.Payload = map[string]any{"payload": l.payload}
			}
			if l.intent != "" {
				intent, lang, conf := l.intent, sc.lang, l.conf
				m.Intent, m.Language, m.Confidence = &intent, &lang, &conf
				sent := firstNonEmpty(l.sentiment, "neutral")
				m.Entities = map[string]any{"sentiment": sent, "provider": "owletly-brain"}
				cx.LastIntent = intent
			}
			id := m.ID
			lastIn = &id
			conv.LastInboundAt = &at
		case "a", "h":
			m.Direction, m.Status, m.Type = DirOut, MsgRead, TypeText
			if sd.now.Sub(at) < 30*time.Minute {
				m.Status = MsgDelivered
			}
			pid := fmt.Sprintf("seed-out:%s:%d", sc.key, i)
			m.ProviderMessageID = &pid
			if l.from == "a" {
				m.Sender, m.Provider, m.ReplyToMessageID = SenderAI, strPtr("owletly-brain"), lastIn
				lang := sc.lang
				m.Language = &lang
				lastIn = nil // one AI reply per inbound
				aiTurns++
			} else {
				m.Sender, m.Provider = SenderHuman, strPtr("human")
			}
			if l.quick {
				m.Type = TypeButtons
				m.Payload = map[string]any{"quick_replies": []contracts.QuickReply{
					{Title: phrase(sc.lang, "কনফার্ম ✓", "Confirm ✓", "Confirm ✓"), Payload: PayloadConfirmOrder},
					{Title: phrase(sc.lang, "পরিবর্তন", "Change", "Change"), Payload: PayloadChangeOrder}}}
			}
			if link != "" && strings.Contains(text, link) {
				m.Type = TypeLink
			}
			conv.LastOutboundAt = &at
		default:
			continue
		}
		conv.LastMessageAt = &at
		msgs = append(msgs, m)
	}
	cx.AITurns = aiTurns
	unread := 0
	for i := len(msgs) - 1; i >= 0 && unread < sc.unreadLast; i-- {
		if msgs[i].Direction != DirIn {
			break
		}
		unread++
	}
	conv.UnreadCount = unread
	if conv.Status == StatusClosed && conv.LastMessageAt != nil {
		at := conv.LastMessageAt.Add(10 * time.Minute)
		conv.ClosedAt = &at
	}
	if conv.HandoffReason != nil {
		at := start.Add(4 * time.Minute)
		if len(msgs) > 1 {
			at = msgs[1].CreatedAt
		}
		conv.HandedOffAt = &at
	}
	return s.d.DB.InTenantTx(ctx, sd.tid, func(tx pgx.Tx) error {
		if _, ok, err := s.st.findConversation(ctx, tx, sc.channel, account, thread, true); err != nil || ok {
			return err
		}
		if err := s.st.insertConversation(ctx, tx, sd.tid, conv); err != nil {
			return err
		}
		for _, m := range msgs {
			if _, err := s.st.insertMessage(ctx, tx, sd.tid, m, conflictNone); err != nil {
				return err
			}
		}
		return s.st.updateConversation(ctx, tx, &conv)
	})
}

// purchases backfills past buyers (closer.purchases) from the orders sales
// seeded without events, so season re-engagement drafts have an audience.
func (sd *seeder) purchases(ctx context.Context) error {
	cp, ok := sd.s.contacts()
	if !ok {
		return nil
	}
	o, err := sd.s.orders()
	if err != nil {
		return nil
	}
	for n := 1; n <= 40; n++ {
		ct, err := cp.FindByPhone(ctx, sd.tid, seedContactPhone(n))
		if err != nil {
			continue
		}
		list, err := o.ListOrdersByContact(ctx, sd.tid, ct.ID, 20)
		if err != nil {
			return err
		}
		for _, snap := range list {
			switch snap.Status {
			case contracts.StatusDraft, contracts.StatusCancelled, contracts.StatusRefused, contracts.StatusReturned:
				continue
			}
			ev := orderEvent{OrderID: snap.ID, Number: snap.Number, ContactID: snap.ContactID, ConfirmedAt: snap.ConfirmedAt, CreatedAt: snap.CreatedAt}
			if ev.ContactID == nil {
				id := ct.ID
				ev.ContactID = &id
			}
			for _, l := range snap.Lines {
				ev.Lines = append(ev.Lines, struct {
					ProductID       uuid.UUID  `json:"product_id"`
					ParentProductID *uuid.UUID `json:"parent_product_id"`
					Qty             qty.Qty    `json:"qty"`
				}{ProductID: l.ProductID, Qty: l.Qty})
			}
			if err := sd.s.recordPurchases(ctx, sd.tid, ev, snap.CreatedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

// broadcastDraft adds a winter re-engagement draft for the past buyers of the hoodie's category.
func (sd *seeder) broadcastDraft(ctx context.Context) error {
	aud := Audience{Kind: AudiencePastBuyers}
	name := "Winter restock — past winter buyers"
	if sp, err := sd.product(ctx, "A2"); err == nil {
		aud.CategoryID, aud.Category = sp.p.CategoryID, sp.p.Category
	}
	if aud.CategoryID == nil && aud.Category == "" {
		aud = Audience{Kind: AudienceConversations, SinceDays: 90}
		name = "Winter restock — recent chats"
	}
	ref := "seed:winter-restock"
	b := Broadcast{ID: closerSeedID(sd.tid, "broadcast", ref), Name: name, Audience: aud, Channel: "any", Status: BroadcastDraft,
		TemplateName: "winter_restock", TemplateLanguage: sd.cfg.WhatsAppTemplateLanguage, TemplateParams: []string{"Fleece Hoodie"},
		Body:   "Sheet eshe gelo! ❄️ Fleece Hoodie, Puffer Jacket ar Kashmiri Shawl abar stock e. Code likhe reply din — ekhoni order kore dibo.",
		Source: "manual", SourceRef: &ref, CreatedBy: "system:seed", CreatedAt: sd.now}
	return sd.s.d.DB.InTenantTx(ctx, sd.tid, func(tx pgx.Tx) error {
		_, err := sd.s.st.insertBroadcast(ctx, tx, sd.tid, b, true)
		return err
	})
}

func apperr409(err error) bool { return err != nil && apperr.IsConflict(err) }
