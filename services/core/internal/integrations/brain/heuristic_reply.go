package brain

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// --- replies -----------------------------------------------------------------------------------

func factString(f map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := f[k]; ok && v != nil {
			if _, isMap := v.(map[string]any); isMap {
				continue
			}
			if _, isList := v.([]any); isList {
				continue
			}
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				return s
			}
		}
	}
	return ""
}

func factMinor(f map[string]any, key string) (int64, bool) {
	switch v := f[key].(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil
	}
	return 0, false
}

func factBool(f map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if b, ok := f[k].(bool); ok {
			return b, true
		}
	}
	return false, false
}

func factList(f map[string]any, key string) []string {
	switch v := f[key].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, x := range v {
			if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

func factMaps(f map[string]any, key string) []map[string]any {
	switch v := f[key].(type) {
	case []map[string]any:
		return v
	case []any:
		var out []map[string]any
		for _, x := range v {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// FormatTaka renders paisa as ৳1,23,456 (Indian grouping; paisa shown only when not whole).
func FormatTaka(minor int64) string { return formatTaka(minor) }

func formatTaka(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole, frac := minor/100, minor%100
	d := strconv.FormatInt(whole, 10)
	if len(d) > 3 {
		head, tail := d[:len(d)-3], d[len(d)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		d = strings.Join(parts, ",") + "," + tail
	}
	s := "৳" + d
	if frac != 0 {
		s += fmt.Sprintf(".%02d", frac)
	}
	if neg {
		s = "-" + s
	}
	return s
}

// replyLang maps mixed → bn (customers writing Bengali script read Bengali).
func replyLang(l string) string {
	switch l {
	case LangBengali, LangEnglish, LangBanglish:
		return l
	case LangMixed:
		return LangBengali
	}
	return LangBanglish
}

type factView struct {
	raw     map[string]any
	product map[string]any
	order   map[string]any
}

func newFactView(f map[string]any) factView {
	if f == nil {
		f = map[string]any{}
	}
	merge := func(nested string, skip string) map[string]any {
		out := map[string]any{}
		if m, ok := f[nested].(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
		}
		for k, v := range f {
			if k != skip {
				out[k] = v
			}
		}
		return out
	}
	return factView{raw: f, product: merge("product", ""), order: merge("order", "product")}
}

func joinList(items []string, lang string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	and := map[string]string{LangEnglish: " and ", LangBengali: " ও ", LangBanglish: " ar "}[lang]
	return strings.Join(items[:len(items)-1], ", ") + and + items[len(items)-1]
}

var missingText = map[string]map[string]string{
	LangEnglish:  {"name": "name", "phone": "phone number", "address": "full delivery address (house, road, area, district)", "size": "size", "color": "colour", "quantity": "quantity"},
	LangBengali:  {"name": "নাম", "phone": "মোবাইল নম্বর", "address": "সম্পূর্ণ ঠিকানা (বাসা, রোড, এলাকা, জেলা)", "size": "সাইজ", "color": "কালার", "quantity": "পরিমাণ"},
	LangBanglish: {"name": "naam", "phone": "mobile number", "address": "full address (basha, road, area, district)", "size": "size", "color": "color", "quantity": "koyta lagbe"},
}

// confirmedStatus are the statuses at which an order is confirmed (D-796: confirmed = ready_for_dispatch). Before it the
// customer's "yes" is received, not a confirmation: shield may still cancel the order or require an advance (BUG-0821;
// the brain's reply.py template says the same).
var confirmedStatus = map[string]bool{"ready_for_dispatch": true, "dispatched": true, "shipped": true, "in_transit": true, "delivered": true}

var statusText = map[string]map[string]string{
	LangEnglish: {"draft": "is being prepared", "pending_verification": "is being verified", "voice_confirming": "is waiting for your confirmation call",
		"advance_required": "needs an advance payment before dispatch", "ready_for_dispatch": "is packed and ready for dispatch",
		"dispatched": "has been handed to the courier", "delivered": "has been delivered", "refused": "was not accepted at delivery",
		"returned": "has been returned to us", "cancelled": "has been cancelled"},
	LangBengali: {"draft": "তৈরি হচ্ছে", "pending_verification": "যাচাই করা হচ্ছে", "voice_confirming": "আপনার কনফার্মেশন কলের অপেক্ষায়",
		"advance_required": "পাঠানোর আগে অগ্রিম পেমেন্ট দরকার", "ready_for_dispatch": "প্যাক করা হয়েছে, পাঠানোর জন্য প্রস্তুত",
		"dispatched": "কুরিয়ারে দেওয়া হয়েছে", "delivered": "ডেলিভারি হয়েছে", "refused": "ডেলিভারির সময় গ্রহণ করা হয়নি",
		"returned": "ফেরত এসেছে", "cancelled": "বাতিল করা হয়েছে"},
	LangBanglish: {"draft": "ready kora hocche", "pending_verification": "verify kora hocche", "voice_confirming": "apnar confirmation call er opekkhay",
		"advance_required": "pathanor age advance payment lagbe", "ready_for_dispatch": "pack kora hoyeche, dispatch er jonno ready",
		"dispatched": "courier e deya hoyeche", "delivered": "delivery hoye geche", "refused": "delivery te receive kora hoy nai",
		"returned": "ferot esheche", "cancelled": "cancel kora hoyeche"},
}

func pick(lang, bn, banglish, en string) string {
	switch lang {
	case LangBengali:
		return bn
	case LangEnglish:
		return en
	}
	return banglish
}

func (fv factView) label() string {
	name := factString(fv.product, "product_name", "name", "title")
	code := factString(fv.product, "product_code", "code", "sku")
	switch {
	case name != "" && code != "":
		return name + " (" + code + ")"
	case name != "":
		return name
	}
	return code
}

func (fv factView) summary(lang string) string {
	var lines []string
	for _, it := range factMaps(fv.order, "items") {
		name := factString(it, "name", "product_name")
		if name == "" {
			continue
		}
		q := ""
		if n, ok := factMinor(it, "quantity"); ok {
			q = pick(lang, fmt.Sprintf("%dটি ", n), fmt.Sprintf("%d ta ", n), fmt.Sprintf("%d × ", n))
		}
		var variant []string
		for _, k := range []string{"size", "color"} {
			if v := factString(it, k); v != "" {
				variant = append(variant, v)
			}
		}
		line := q + name
		if len(variant) > 0 {
			line += " (" + strings.Join(variant, ", ") + ")"
		}
		lines = append(lines, line)
	}
	total, hasTotal := factMinor(fv.order, "total_minor")
	if len(lines) == 0 && !hasTotal {
		return ""
	}
	text := ""
	if len(lines) > 0 {
		text = pick(lang, "অর্ডার: ", "Order: ", "Order summary: ") + joinList(lines, lang)
	}
	if hasTotal {
		t := pick(lang, "মোট "+formatTaka(total), "total "+formatTaka(total), "total "+formatTaka(total))
		if d, ok := factMinor(fv.order, "delivery_charge_minor"); ok {
			t += pick(lang, " (ডেলিভারি চার্জ "+formatTaka(d)+" সহ)", " (delivery charge "+formatTaka(d)+" soho)", " (incl. delivery "+formatTaka(d)+")")
		}
		if text == "" {
			text = t
		} else {
			text += " — " + t
		}
	}
	return text + pick(lang, "।", ".", ".")
}

func (fv factView) missing() []string {
	var out []string
	for _, m := range factList(fv.raw, "missing") {
		if _, ok := missingText[LangEnglish][m]; ok {
			out = append(out, m)
		}
	}
	return out
}

func (fv factView) nextStep(lang string) string {
	missing := fv.missing()
	if len(missing) == 0 {
		return pick(lang, "অর্ডারটি কনফার্ম করে দেব?", "Order ta confirm kore dibo?", "Shall I confirm the order?")
	}
	var names []string
	for _, m := range missing {
		names = append(names, missingText[lang][m])
	}
	items := joinList(names, lang)
	return pick(lang, "এখন আপনার "+items+" দিন।", "Ekhon apnar "+items+" din.", "Please also send your "+items+".")
}

func (fv factView) productSentences(lang string) []string {
	var parts []string
	label := fv.label()
	price, hasPrice := factMinor(fv.product, "price_minor")
	if sp, ok := factMinor(fv.product, "sale_price_minor"); ok {
		price, hasPrice = sp, true
	}
	switch {
	case hasPrice && label != "":
		parts = append(parts, pick(lang, label+" এর দাম "+formatTaka(price)+"।", label+" er dam "+formatTaka(price)+".", label+" costs "+formatTaka(price)+"."))
	case hasPrice:
		parts = append(parts, pick(lang, "দাম "+formatTaka(price)+"।", "Dam "+formatTaka(price)+".", "The price is "+formatTaka(price)+"."))
	}
	if lp, ok := factMinor(fv.product, "list_price_minor"); ok && hasPrice && lp > price {
		parts = append(parts, pick(lang, "নিয়মিত দাম "+formatTaka(lp)+"।", "Regular dam "+formatTaka(lp)+".", "Regular price "+formatTaka(lp)+"."))
	}
	if ev := factString(fv.product, "event_name"); ev != "" && hasPrice {
		parts = append(parts, pick(lang, "("+ev+" অফার)", "("+ev+" offer)", "("+ev+" offer)"))
	}
	if sizes := factList(fv.product, "sizes"); len(sizes) > 0 {
		parts = append(parts, pick(lang, "সাইজ: ", "Size: ", "Sizes: ")+strings.Join(sizes, ", ")+pick(lang, "।", ".", "."))
	}
	if cs := factList(fv.product, "colors"); len(cs) > 0 {
		parts = append(parts, pick(lang, "কালার: ", "Color: ", "Colours: ")+strings.Join(cs, ", ")+pick(lang, "।", ".", "."))
	}
	if pre, ok := factBool(fv.product, "pre_order"); ok && pre {
		parts = append(parts, pick(lang, "এটি প্রি-অর্ডারে পাওয়া যাচ্ছে।", "Eta pre-order e pawa jacche.", "It's available as a pre-order."))
	} else if in, ok := factBool(fv.product, "in_stock", "available"); ok {
		if in {
			parts = append(parts, pick(lang, "স্টকে আছে।", "Stock e ache.", "It's in stock."))
		} else {
			parts = append(parts, pick(lang, "দুঃখিত, এখন স্টকে নেই।", "Sorry, ekhon stock e nei.", "Sorry, it's out of stock right now."))
		}
	}
	return parts
}

// Reply implements Client. Prices, stock, links and order facts are stated only when present in Facts.
func (h *Heuristic) Reply(_ context.Context, req ReplyRequest) (Reply, error) {
	fv := newFactView(req.Facts)
	lang := replyLang(req.Language)
	who := factString(fv.raw, "customer_name")
	shop := factString(req.Persona, "shop_name")
	if shop == "" {
		shop = factString(fv.raw, "shop_name")
	}
	msg := strings.ToLower(req.Message)
	sp := func(s string) string {
		if s == "" {
			return ""
		}
		return " " + s
	}
	num := ""
	if n := factString(fv.order, "order_number", "number"); n != "" {
		num = " " + n
	}
	status := strings.ToLower(factString(fv.order, "status", "order_status"))
	var text string
	switch req.Intent {
	case IntentGreeting:
		word := pick(lang, "হ্যালো", "Hello", "Hello")
		if strings.Contains(msg, "salam") || strings.Contains(msg, "সালাম") || strings.Contains(msg, "assalam") {
			word = pick(lang, "ওয়ালাইকুম আসসালাম", "Walaikum assalam", "Wa alaikum assalam")
		}
		welcome := ""
		if shop != "" {
			stop := "." // a shop name that already ends a sentence ("Dhaka Threads Ltd.") takes no second full stop
			if strings.HasSuffix(shop, ".") || strings.HasSuffix(shop, "!") || strings.HasSuffix(shop, "?") {
				stop = ""
			}
			welcome = pick(lang, " "+shop+"-এ আপনাকে স্বাগতম।", " "+shop+" e apnake swagotom.", " Welcome to "+shop+stop)
		}
		text = word + sp(who) + "!" + welcome + pick(lang, " কীভাবে সাহায্য করতে পারি?", " Kivabe help korte pari?", " How can I help you today?")
	case IntentSmalltalk:
		text = pick(lang, "অনেক ধন্যবাদ"+sp(who)+"! অর্ডার করতে চাইলে বা কোনো তথ্য লাগলে জানাবেন।",
			"Onek dhonnobad"+sp(who)+"! Order korte chaile ba kono info lagle janaben.",
			"Thank you so much! Let me know if you'd like to order or need any details.")
	case IntentPriceInquiry, IntentProductInquiry, IntentAvailability:
		parts := fv.productSentences(lang)
		if len(parts) == 0 {
			var opts []string
			for _, p := range factMaps(fv.raw, "products") {
				label := factString(p, "name", "product_name")
				if c := factString(p, "code", "product_code"); c != "" {
					label += " (" + c + ")"
				}
				if pm, ok := factMinor(p, "price_minor"); ok {
					label += " " + formatTaka(pm)
				}
				opts = append(opts, label)
			}
			if len(opts) > 0 {
				parts = append(parts, pick(lang, "এগুলো পাওয়া যাচ্ছে: ", "Egulo pawa jacche: ", "Here's what we have: ")+strings.Join(opts, "; ")+pick(lang, "।", ".", "."))
			}
		}
		if len(parts) == 0 {
			text = pick(lang, "কোন প্রোডাক্টটি দেখছেন? প্রোডাক্ট কোড বা একটি স্ক্রিনশট পাঠান, এখনই দাম জানাচ্ছি।",
				"Kon product ta dekhchen? Product code ba ekta screenshot pathan, ekhoni dam janacchi.",
				"Which product are you looking at? Send the product code or a screenshot and I'll check the price right away.")
		} else {
			text = strings.Join(parts, " ") + " " + pick(lang, "অর্ডার করতে চাইলে জানাবেন।", "Order korte chaile janaben.", "Let me know if you'd like to order.")
		}
	case IntentOrderIntent:
		parts := []string{pick(lang, "চমৎকার পছন্দ"+sp(who)+"!", "Darun choice"+sp(who)+"!", "Great choice!")}
		if s := fv.summary(lang); s != "" {
			parts = append(parts, s)
		}
		if url := factString(fv.raw, "checkout_url"); url != "" {
			parts = append(parts, pick(lang, "এই লিংক থেকে অর্ডারটি কনফার্ম করুন: "+url, "Ei link theke order ta confirm korun: "+url, "Please confirm your order here: "+url))
		} else {
			parts = append(parts, fv.nextStep(lang))
		}
		text = strings.Join(parts, " ")
	case IntentProvidePhone, IntentProvideAddress:
		parts := []string{pick(lang, "ধন্যবাদ, নোট করে নিয়েছি।", "Dhonnobad, note kore nilam.", "Thank you, noted.")}
		if s := fv.summary(lang); s != "" && len(fv.missing()) == 0 {
			parts = append(parts, s)
		}
		if url := factString(fv.raw, "checkout_url"); url != "" {
			parts = append(parts, pick(lang, "এই লিংক থেকে অর্ডারটি কনফার্ম করুন: "+url, "Ei link theke order ta confirm korun: "+url, "Please confirm your order here: "+url))
		} else {
			parts = append(parts, fv.nextStep(lang))
		}
		text = strings.Join(parts, " ")
	case IntentConfirmOrder:
		if num != "" && status != "" && status != "draft" && status != "cancelled" && status != "canceled" {
			tot := ""
			if t, ok := factMinor(fv.order, "total_minor"); ok {
				tot = pick(lang, ", মোট "+formatTaka(t), ", total "+formatTaka(t), ", total "+formatTaka(t))
			}
			st, known := statusText[lang][status]
			switch {
			case confirmedStatus[status]:
				text = pick(lang, "আপনার অর্ডার"+num+" কনফার্ম হয়েছে"+tot+"। পাঠানোর সাথে সাথে জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" confirm hoyeche"+tot+". Pathanor sathe sathe janiye dibo. Dhonnobad!",
					"Your order"+num+" is confirmed"+tot+". We'll let you know as soon as it ships. Thank you!")
			case status == "pending_verification": // not confirmed yet (BUG-0821): received, confirmed after the check
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"। ছোট একটি যাচাইয়ের পর কনফার্ম করে জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+". Chhoto ekta check er por confirm kore janiye dibo. Dhonnobad!",
					"We've received your order"+num+tot+". We'll confirm it after a quick check and let you know. Thank you!")
			case known: // received, and what happens before it is confirmed (a call, an advance) or what happened
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"; অর্ডারটি "+st+"। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+"; order ta "+st+". Dhonnobad!",
					"We've received your order"+num+tot+"; it "+st+". Thank you!")
			default:
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"। কনফার্ম হলেই জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+". Confirm hole janiye dibo. Dhonnobad!",
					"We've received your order"+num+tot+". We'll let you know once we confirm it. Thank you!")
			}
		} else {
			text = pick(lang, "কনফার্ম করার জন্য ধন্যবাদ! অর্ডারটি প্রসেস করা হচ্ছে।", "Confirm korar jonno dhonnobad! Order ta process kora hocche.",
				"Thank you for confirming! We're processing your order.")
		}
	case IntentCancelOrder:
		switch status {
		case "cancelled":
			text = pick(lang, "আপনার অর্ডার"+num+" বাতিল করা হয়েছে।", "Apnar order"+num+" cancel kora hoyeche.", "Your order"+num+" has been cancelled.")
		case "dispatched", "delivered":
			text = pick(lang, "আপনার অর্ডার"+num+" ইতিমধ্যে পাঠানো হয়ে গেছে, আমাদের একজন প্রতিনিধি যোগাযোগ করবেন।",
				"Apnar order"+num+" already pathano hoye geche, amader ekjon representative jogajog korben.",
				"Your order"+num+" has already left our warehouse; a team member will contact you.")
		default:
			text = pick(lang, "বুঝতে পেরেছি। অর্ডার"+num+" বাতিলের অনুরোধ পেয়েছি।", "Bujhte perechi. Order"+num+" cancel er request peyechi.",
				"Understood. We've received your request to cancel order"+num+".")
		}
	case IntentOrderStatus:
		if st, ok := statusText[lang][status]; ok {
			parts := []string{pick(lang, "আপনার অর্ডার"+num+" "+st+"।", "Apnar order"+num+" "+st+".", "Your order"+num+" "+st+".")}
			if tid := factString(fv.order, "tracking_id"); tid != "" {
				c := factString(fv.order, "courier")
				parts = append(parts, strings.TrimSpace(c+" tracking ID: "+tid))
			}
			text = strings.Join(parts, " ")
		} else {
			text = pick(lang, "আপনার অর্ডার নম্বর বা যে মোবাইল নম্বর দিয়ে অর্ডার করেছেন সেটি দিন।",
				"Apnar order number ba je mobile number diye order korechen seta din.",
				"Please share your order number or the phone number you ordered with.")
		}
	case IntentComplaint:
		text = pick(lang, "এমন অভিজ্ঞতার জন্য আমরা সত্যিই দুঃখিত। প্রোডাক্টের একটি ছবি ও অর্ডার নম্বর পাঠান, আমাদের টিম দ্রুত সমাধান করবে।",
			"Emon ovigotar jonno amra sotti dukkhito. Product er ekta chobi ar order number pathan, amader team druto somadhan korbe.",
			"We're really sorry about this. Please send a photo of the product and your order number — our team will sort it out quickly.")
	case IntentHumanHandoff:
		text = pick(lang, "অবশ্যই, এখনই আমাদের একজন প্রতিনিধির সাথে যুক্ত করে দিচ্ছি।", "Obosshoi, ekhoni amader ekjon representative er sathe connect kore dicchi.",
			"Sure, I'm connecting you with a team member now.")
		if hours := factString(fv.raw, "support_hours"); hours != "" {
			text += pick(lang, " আমাদের টিম "+hours+" সময়ে অ্যাক্টিভ থাকে।", " Amader team "+hours+" active thake.", " Our team is available "+hours+".")
		}
	default:
		text = pick(lang, "দুঃখিত, ঠিক বুঝতে পারিনি। দাম, স্টক, ডেলিভারি বা অর্ডার নিয়ে জানতে চাইলে লিখুন।",
			"Sorry, thik bujhte pari nai. Dam, stock, delivery ba order niye jante chaile likhun.",
			"Sorry, I didn't quite get that. You can ask me about price, stock or delivery, or place an order.")
	}
	return Reply{Text: strings.TrimSpace(text), Provider: ProviderHeuristic, Language: lang}, nil
}
