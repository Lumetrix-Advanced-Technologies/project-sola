package closer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Closer-rendered texts for procedural turns that have no intent template in
// owletly-brain (voice / image fallbacks, cancel confirmation, picks line, order
// notifications, broadcast drafts). They contain only values closer took from
// ports (prices from Catalog.QuotePrice, order facts from Orders) — the same
// guardrail as brain replies (contract §9).

func phrase(lang, bn, banglish, en string) string {
	switch lang {
	case brain.LangBengali, brain.LangMixed:
		return bn
	case brain.LangEnglish:
		return en
	}
	return banglish
}

func formatMoney(minor int64, currency string) string {
	if currency == "" || strings.EqualFold(currency, "BDT") {
		return brain.FormatTaka(minor)
	}
	return money.New(minor, currency).Format()
}

// Pick is a product shown with a greeting.
type Pick struct {
	Name       string
	Code       string
	PriceMinor int64
	Currency   string
	Label      string // event / season label, e.g. "Winter Sale 2026"
}

func picksLine(lang string, picks []Pick) string {
	if len(picks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(picks))
	for _, p := range picks {
		s := p.Name
		if p.Code != "" {
			s += " (" + p.Code + ")"
		}
		s += " " + formatMoney(p.PriceMinor, p.Currency)
		if p.Label != "" {
			s += " — " + p.Label
		}
		parts = append(parts, s)
	}
	head := phrase(lang, "এই সপ্তাহের জনপ্রিয়: ", "Ei shoptaher top picks: ", "Top picks this week: ")
	tail := phrase(lang, " কোডটি লিখলেই বিস্তারিত পাঠাব।", " Code ta likhlei details pathabo.", " Send a code for details.")
	return head + strings.Join(parts, " · ") + "." + tail
}

func voiceAskToType(lang string) string {
	return phrase(lang,
		"দুঃখিত, এই মুহূর্তে ভয়েস মেসেজ শুনতে পারছি না। অনুগ্রহ করে লিখে পাঠান, এখনই সাহায্য করছি।",
		"Sorry, ei muhurte voice message shunte parchi na. Please likhe pathan, ekhoni help korchi.",
		"Sorry, I can't listen to voice messages right now. Please type your message and I'll help right away.")
}

func imageAskCode(lang string) string {
	return phrase(lang,
		"ছবিটির জন্য ধন্যবাদ! কোন প্রোডাক্ট দেখছেন বুঝতে প্রোডাক্ট কোডটি (যেমন A12) লিখে পাঠান, এখনই দাম জানাচ্ছি।",
		"Chobi ta pathanor jonno dhonnobad! Kon product ta dekhchen bujhte product code ta (jemon A12) likhe pathan, ekhoni dam janacchi.",
		"Thanks for the picture! Please send the product code (like A12) so I can check the price for you.")
}

func cancelConfirmQuestion(lang, number string) string {
	n := ""
	if number != "" {
		n = " " + number
	}
	return phrase(lang,
		"আপনি কি অর্ডার"+n+" বাতিল করতে চান? নিশ্চিত করতে \"হ্যাঁ\" লিখুন।",
		"Apni ki order"+n+" cancel korte chan? Confirm korte \"ha\" likhun.",
		"Do you want to cancel order"+n+"? Reply \"yes\" to confirm.")
}

func cancelKept(lang string) string {
	return phrase(lang, "ঠিক আছে, অর্ডারটি বহাল থাকছে।", "Thik ache, order ta thakche.", "Okay, your order stays as it is.")
}

func orderNotPlaced(lang string) string {
	return phrase(lang,
		"ঠিক আছে, অর্ডারটি এখনও করা হয়নি। কিছু পরিবর্তন করতে চাইলে জানাবেন।",
		"Thik ache, order ta ekhono kora hoy nai. Kichu change korte chaile janaben.",
		"No problem, the order has not been placed. Tell me if you'd like to change anything.")
}

func orderFailedRetry(lang string) string {
	return phrase(lang,
		"দুঃখিত, অর্ডারটি এই মুহূর্তে করা গেল না। আমাদের একজন প্রতিনিধি শিগগিরই যোগাযোগ করবেন।",
		"Dukkhito, order ta ei muhurte kora gelo na. Amader ekjon representative shigroi jogajog korben.",
		"Sorry, I couldn't place the order just now. A team member will contact you shortly.")
}

func priceChanged(lang string) string {
	return phrase(lang,
		"দুঃখিত, এর মধ্যে দাম পরিবর্তন হয়েছে। নতুন দামটি দেখে আবার কনফার্ম করুন।",
		"Dukkhito, er moddhe dam change hoyeche. Notun dam ta dekhe abar confirm korun.",
		"Sorry, the price changed in the meantime. Please check the new total and confirm again.")
}

func outOfStockNow(lang, name string) string {
	return phrase(lang,
		"দুঃখিত, "+name+" এই মুহূর্তে স্টকে নেই। অন্য সাইজ বা প্রোডাক্ট দেখতে চাইলে জানাবেন।",
		"Dukkhito, "+name+" ei muhurte stock e nei. Onno size ba product dekhte chaile janaben.",
		"Sorry, "+name+" is out of stock right now. Tell me if you'd like another size or product.")
}

func rateLimitedNote(lang string) string {
	return phrase(lang, "একটু অপেক্ষা করুন, আপনার মেসেজগুলো দেখছি।", "Ektu wait korun, apnar message gulo dekhchi.",
		"One moment please, I'm going through your messages.")
}

func orderNotification(lang, status, number string, totalMinor int64, currency, courier, tracking string) string {
	n := ""
	if number != "" {
		n = " " + number
	}
	switch status {
	case "pending_verification":
		tot := ""
		if totalMinor > 0 {
			tot = formatMoney(totalMinor, currency)
		}
		return phrase(lang,
			"ধন্যবাদ! আপনার অর্ডার"+n+" আমরা পেয়েছি"+ifs(tot != "", " (মোট "+tot+")", "")+"। যাচাইয়ের পর দ্রুত পাঠিয়ে দেব।",
			"Dhonnobad! Apnar order"+n+" amra peyechi"+ifs(tot != "", " (total "+tot+")", "")+". Verify korar por druto pathiye dibo.",
			"Thank you! We've received your order"+n+ifs(tot != "", " (total "+tot+")", "")+". We'll ship it as soon as it's verified.")
	case "dispatched":
		track := ""
		if tracking != "" {
			track = strings.TrimSpace(courier + " tracking ID: " + tracking)
		}
		return phrase(lang,
			"সুখবর! আপনার অর্ডার"+n+" কুরিয়ারে দেওয়া হয়েছে।"+ifs(track != "", " "+track+"।", ""),
			"Shukhobor! Apnar order"+n+" courier e deya hoyeche."+ifs(track != "", " "+track+".", ""),
			"Good news! Your order"+n+" has been handed to the courier."+ifs(track != "", " "+track+".", ""))
	case "delivered":
		return phrase(lang,
			"আপনার অর্ডার"+n+" ডেলিভারি হয়েছে। আমাদের থেকে কেনার জন্য ধন্যবাদ!",
			"Apnar order"+n+" delivery hoye geche. Amader theke kenar jonno dhonnobad!",
			"Your order"+n+" has been delivered. Thank you for shopping with us!")
	case "cancelled":
		return phrase(lang,
			"আপনার অর্ডার"+n+" বাতিল করা হয়েছে। কোনো প্রশ্ন থাকলে জানাবেন।",
			"Apnar order"+n+" cancel kora hoyeche. Kono proshno thakle janaben.",
			"Your order"+n+" has been cancelled. Let us know if you have any questions.")
	}
	return ""
}

func voucherNotification(lang, code, value, expires string) string {
	return phrase(lang,
		fmt.Sprintf("অভিনন্দন! আপনি জিতেছেন %s। আপনার ভাউচার কোড: %s (মেয়াদ %s পর্যন্ত)। অর্ডারের সময় কোডটি ব্যবহার করুন।", value, code, expires),
		fmt.Sprintf("Ovinondon! Apni jitechen %s. Apnar voucher code: %s (meyad %s porjonto). Order er somoy code ta use korun.", value, code, expires),
		fmt.Sprintf("Congratulations! You won %s. Your voucher code: %s (valid until %s). Use it when you order.", value, code, expires))
}

func seasonBroadcastBody(lang, product, startsOn string) string {
	return phrase(lang,
		fmt.Sprintf("নতুন সিজন শুরু হচ্ছে %s থেকে! আপনার প্রিয় %s আবার চলে এসেছে। দেখতে বা অর্ডার করতে এই মেসেজের উত্তর দিন।", startsOn, product),
		fmt.Sprintf("Notun season shuru hocche %s theke! Apnar priyo %s abar chole esheche. Dekhte ba order korte ei message er reply din.", startsOn, product),
		fmt.Sprintf("A new season starts on %s! %s is back. Reply to this message to see it or to order.", startsOn, product))
}

func testMessage(persona string) string {
	return "✓ " + persona + ": test message — your channel is connected."
}

// legacyPersonaNames are old platform defaults that a saved settings form may have persisted. They name the
// software vendor, so they are treated as unset (D-587: the agent speaks for the shop, never as Owletly).
var legacyPersonaNames = []string{"owletly"}

// personaName is the agent's name in replies: the merchant's persona_name, or "<shop name> assistant" when it is
// empty (the default) or a legacy vendor name, or "Shop assistant" when the shop's name is unknown.
func personaName(configured, shop string) string {
	n := strings.TrimSpace(configured)
	if n != "" && !slices.Contains(legacyPersonaNames, strings.ToLower(n)) {
		return n
	}
	if shop = strings.TrimSpace(shop); shop != "" {
		return shop + " assistant"
	}
	return "Shop assistant"
}

func ifs(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}
