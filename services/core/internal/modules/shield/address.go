package shield

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/patihash/owletly/core/internal/contracts"
)

// AddressParserVersion is recorded in every assessment snapshot (fraud-scoring §3.6).
const AddressParserVersion = "bd-v1"

// AddressQuality is the result of the bd-v1 address parser.
type AddressQuality struct {
	Q                float64 `json:"q"`
	District         string  `json:"district,omitempty"` // canonical name when resolved
	DistrictResolved bool    `json:"district_resolved" ts:"?"`
	DistrictSource   string  `json:"district_source,omitempty"` // field | text | brain
	UpazilaResolved  bool    `json:"upazila_resolved" ts:"?"`
	StreetDetail     bool    `json:"street_detail" ts:"?"`
	Landmark         bool    `json:"landmark" ts:"?"`
	Parser           string  `json:"parser"`
}

// bdDistricts maps every spelling we accept (normalised with normPlace) to the
// canonical name of the 64 districts of Bangladesh.
var bdDistricts = func() map[string]string {
	groups := [][]string{
		{"Dhaka", "ঢাকা", "Dacca"}, {"Faridpur", "ফরিদপুর"}, {"Gazipur", "গাজীপুর"}, {"Gopalganj", "গোপালগঞ্জ"},
		{"Kishoreganj", "কিশোরগঞ্জ", "Kishorganj"}, {"Madaripur", "মাদারীপুর"}, {"Manikganj", "মানিকগঞ্জ"},
		{"Munshiganj", "মুন্সীগঞ্জ", "মুন্সিগঞ্জ"}, {"Narayanganj", "নারায়ণগঞ্জ", "নারায়ণগঞ্জ", "Narayangonj"},
		{"Narsingdi", "নরসিংদী", "Narshingdi"}, {"Rajbari", "রাজবাড়ী"}, {"Shariatpur", "শরীয়তপুর", "শরীয়তপুর"},
		{"Tangail", "টাঙ্গাইল"}, {"Bandarban", "বান্দরবান"}, {"Brahmanbaria", "ব্রাহ্মণবাড়িয়া", "B. Baria", "Brahmonbaria"},
		{"Chandpur", "চাঁদপুর"}, {"Chattogram", "চট্টগ্রাম", "Chittagong", "Ctg"}, {"Cumilla", "কুমিল্লা", "Comilla"},
		{"Cox's Bazar", "কক্সবাজার", "Coxs Bazar", "Cox Bazar"}, {"Feni", "ফেনী"}, {"Khagrachhari", "খাগড়াছড়ি", "Khagrachari"},
		{"Lakshmipur", "লক্ষ্মীপুর", "Laxmipur"}, {"Noakhali", "নোয়াখালী", "নোয়াখালী"}, {"Rangamati", "রাঙ্গামাটি", "রাঙামাটি"},
		{"Bogura", "বগুড়া", "বগুড়া", "Bogra"}, {"Chapai Nawabganj", "চাঁপাইনবাবগঞ্জ", "Chapainawabganj", "Nawabganj"},
		{"Joypurhat", "জয়পুরহাট", "জয়পুরহাট", "Jaipurhat"}, {"Naogaon", "নওগাঁ"}, {"Natore", "নাটোর"}, {"Pabna", "পাবনা"},
		{"Rajshahi", "রাজশাহী"}, {"Sirajganj", "সিরাজগঞ্জ"}, {"Bagerhat", "বাগেরহাট"}, {"Chuadanga", "চুয়াডাঙ্গা", "চুয়াডাঙ্গা"},
		{"Jashore", "যশোর", "Jessore"}, {"Jhenaidah", "ঝিনাইদহ", "Jhenidah"}, {"Khulna", "খুলনা"}, {"Kushtia", "কুষ্টিয়া", "কুষ্টিয়া"},
		{"Magura", "মাগুরা"}, {"Meherpur", "মেহেরপুর"}, {"Narail", "নড়াইল", "নড়াইল"}, {"Satkhira", "সাতক্ষীরা"},
		{"Barguna", "বরগুনা"}, {"Barishal", "বরিশাল", "Barisal"}, {"Bhola", "ভোলা"}, {"Jhalokati", "ঝালকাঠি", "Jhalakathi", "Jhalokathi"},
		{"Patuakhali", "পটুয়াখালী", "পটুয়াখালী"}, {"Pirojpur", "পিরোজপুর"}, {"Habiganj", "হবিগঞ্জ"},
		{"Moulvibazar", "মৌলভীবাজার", "Maulvibazar", "Moulvi Bazar"}, {"Sunamganj", "সুনামগঞ্জ"}, {"Sylhet", "সিলেট"},
		{"Dinajpur", "দিনাজপুর"}, {"Gaibandha", "গাইবান্ধা"}, {"Kurigram", "কুড়িগ্রাম", "কুড়িগ্রাম"}, {"Lalmonirhat", "লালমনিরহাট"},
		{"Nilphamari", "নীলফামারী"}, {"Panchagarh", "পঞ্চগড়", "পঞ্চগড়"}, {"Rangpur", "রংপুর"}, {"Thakurgaon", "ঠাকুরগাঁও"},
		{"Jamalpur", "জামালপুর"}, {"Mymensingh", "ময়মনসিংহ", "ময়মনসিংহ"}, {"Netrokona", "নেত্রকোণা", "নেত্রকোনা", "Netrakona"},
		{"Sherpur", "শেরপুর"},
	}
	m := map[string]string{}
	for _, g := range groups {
		for _, v := range g {
			m[normPlace(v)] = g[0]
		}
	}
	return m
}()

// metroThanas are well-known metropolitan thanas/areas (city addresses often
// name the thana in the area field instead of an upazila).
var metroThanas = func() map[string]bool {
	names := []string{"Dhanmondi", "Gulshan", "Banani", "Mirpur", "Mohammadpur", "Uttara", "Motijheel", "Badda", "Tejgaon",
		"Ramna", "Lalbagh", "Kotwali", "Pallabi", "Khilgaon", "Shyampur", "Jatrabari", "Demra", "Cantonment", "Kafrul",
		"Adabor", "Hazaribagh", "Kamrangirchar", "Sutrapur", "Wari", "Gendaria", "Chawkbazar", "Bangshal", "Shahbagh",
		"Paltan", "Rampura", "Sabujbagh", "Mugda", "Khilkhet", "Vatara", "Bashundhara", "Turag", "Dakshinkhan", "Uttarkhan",
		"Shah Ali", "Rupnagar", "Darus Salam", "Kalabagan", "New Market", "Shyamoli", "Mohakhali", "Farmgate", "Baridhara",
		"Panchlaish", "Double Mooring", "Halishahar", "Pahartali", "Bayazid", "Chandgaon", "Bakalia", "Khulshi", "Agrabad",
		"Sonadanga", "Boalia", "Zindabazar", "Tongi", "Savar", "Keraniganj", "Fatullah", "Siddhirganj",
		"ধানমন্ডি", "গুলশান", "বনানী", "মিরপুর", "মোহাম্মদপুর", "উত্তরা", "মতিঝিল", "বাড্ডা", "তেজগাঁও", "যাত্রাবাড়ী"}
	m := map[string]bool{}
	for _, n := range names {
		m[normPlace(n)] = true
	}
	return m
}()

var (
	reStreet   = regexp.MustCompile(`(?i)(\b(house|home|holding|hold|road|rd|flat|apt|apartment|block|sector|lane|avenue|ave|building|bldg|floor|level|plot|para|mohalla|village|vill|gram|street|st|c/a|r/a|h#|h/no|r/no)\b|\d+\s*/\s*\d*[a-z]?|#\s*\d+|বাড়ি|বাসা|হোল্ডিং|রোড|সড়ক|সড়ক|ফ্ল্যাট|লেন|ব্লক|সেক্টর|গ্রাম|মহল্লা|পাড়া|পাড়া|তলা)`)
	reLandmark = regexp.MustCompile(`(?i)(\b(near|opposite|opp|beside|behind|next to|in front of|landmark|mosque|masjid|school|college|madrasa|madrasha|hospital|clinic|bank|market|bazar|bazaar|mor|more|chowrasta|chottor|station|pump|tower|plaza|mall|park|office|pashe|kache|samne)\b|মসজিদ|স্কুল|কলেজ|মাদ্রাসা|হাসপাতাল|বাজার|মোড়|মোড়|মার্কেট|পাশে|কাছে|সামনে|স্টেশন|অফিস)`)
)

// normPlace lower-cases, drops punctuation/spaces and administrative suffixes.
func normPlace(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, suf := range []string{" district", " zila", " zilla", " sadar", " city", " জেলা", " সদর"} {
		s = strings.TrimSuffix(s, suf)
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// resolveDistrict returns the canonical district for a free-text value.
func resolveDistrict(s string) (string, bool) {
	if s = strings.TrimSpace(s); s == "" {
		return "", false
	}
	if d, ok := bdDistricts[normPlace(s)]; ok {
		return d, true
	}
	return "", false
}

// districtInText scans comma/space separated parts (and word pairs) of text.
func districtInText(text string) (string, bool) {
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '-' }) {
		if d, ok := resolveDistrict(part); ok {
			return d, true
		}
		words := strings.Fields(part)
		for i := range words {
			if d, ok := resolveDistrict(words[i]); ok {
				return d, true
			}
			if i+1 < len(words) {
				if d, ok := resolveDistrict(words[i] + " " + words[i+1]); ok {
					return d, true
				}
			}
		}
	}
	return "", false
}

func isThana(s string) bool {
	n := normPlace(s)
	if n == "" {
		return false
	}
	if metroThanas[n] {
		return true
	}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		if metroThanas[normPlace(w)] {
			return true
		}
	}
	return false
}

// AssessAddress computes q for an address (fraud-scoring §3.6, bd-v1):
// q = 0.4·[district resolved] + 0.3·[upazila/thana resolved] + 0.2·[street-level detail] + 0.1·[landmark or delivery note].
// brainDistrict is the district owletly-brain extracted from the address text ("" = not asked / none).
func AssessAddress(a contracts.Address, deliveryNote, brainDistrict string) AddressQuality {
	aq := AddressQuality{Parser: AddressParserVersion}
	if a.IsZero() && strings.TrimSpace(deliveryNote) == "" {
		return aq
	}
	full := strings.Join([]string{a.Line1, a.Area, a.Upazila, a.District}, ", ")
	if d, ok := resolveDistrict(a.District); ok {
		aq.District, aq.DistrictResolved, aq.DistrictSource = d, true, "field"
	} else if d, ok := districtInText(full); ok {
		aq.District, aq.DistrictResolved, aq.DistrictSource = d, true, "text"
	} else if d, ok := resolveDistrict(brainDistrict); ok {
		aq.District, aq.DistrictResolved, aq.DistrictSource = d, true, "brain"
	}
	up := strings.TrimSpace(a.Upazila)
	// an upazila field that merely repeats the district is not upazila detail ("Bogura Sadar" is)
	if len([]rune(up)) >= 3 && !strings.EqualFold(up, aq.District) && !strings.EqualFold(up, strings.TrimSpace(a.District)) {
		aq.UpazilaResolved = true
	} else if isThana(a.Area) || isThana(a.Line1) || isThana(up) {
		aq.UpazilaResolved = true
	}
	aq.StreetDetail = reStreet.MatchString(a.Line1) || reStreet.MatchString(a.Area)
	// "landmark or delivery note present" (§3.6): any delivery note counts
	aq.Landmark = reLandmark.MatchString(a.Line1) || reLandmark.MatchString(a.Area) || strings.TrimSpace(deliveryNote) != ""
	q := 0.0
	if aq.DistrictResolved {
		q += 0.4
	}
	if aq.UpazilaResolved {
		q += 0.3
	}
	if aq.StreetDetail {
		q += 0.2
	}
	if aq.Landmark {
		q += 0.1
	}
	aq.Q = round6(q)
	return aq
}

// needsBrain reports whether the local gazetteer could not resolve the district. Only a Bangladeshi address has one:
// an international address (outside Bangladesh, BUG-0490) is never sent to the brain to guess a district.
func needsBrain(a contracts.Address) bool {
	if a.IsZero() || !a.IsBangladeshi() {
		return false
	}
	if _, ok := resolveDistrict(a.District); ok {
		return false
	}
	_, ok := districtInText(strings.Join([]string{a.Line1, a.Area, a.Upazila, a.District}, ", "))
	return !ok
}

// parseAddressText turns a spoken/typed one-line address ("House 12, Road 5,
// Dhanmondi, Dhaka") into a structured address (best effort: last part that
// is a district becomes District, the part before it Area).
func parseAddressText(s string, fallback contracts.Address) (contracts.Address, bool) {
	parts := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return contracts.Address{}, false
	}
	out := contracts.Address{Country: orStr(fallback.Country, "BD")}
	di := -1
	for i := len(parts) - 1; i >= 0; i-- {
		if d, ok := resolveDistrict(parts[i]); ok {
			out.District, di = d, i
			break
		}
	}
	if di < 0 {
		out.District, out.Division = fallback.District, fallback.Division
		di = len(parts)
	} else if out.District == fallback.District {
		out.Division = fallback.Division
	}
	rest := parts[:di]
	switch len(rest) {
	case 0:
		return contracts.Address{}, false
	case 1:
		out.Line1 = rest[0]
	default:
		out.Line1 = strings.Join(rest[:len(rest)-1], ", ")
		out.Area = rest[len(rest)-1]
	}
	return out, out.Line1 != "" && out.District != ""
}

func orStr(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
