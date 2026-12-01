package checkout

import (
	"strings"
	"sync"
	"unicode"
)

// District is one of Bangladesh's 64 districts (checkout page dropdown and address validation).
// ID is stable and URL-safe ("cox-s-bazar"); it matches apps/checkout/src/districts.ts.
type District struct {
	ID       string `json:"id"`
	Name     string `json:"name"`    // canonical English spelling, what orders store
	NameBN   string `json:"name_bn"` // Bangla
	Division string `json:"division"`
}

// Division is one of the 8 administrative divisions.
type Division struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	NameBN string `json:"name_bn"`
}

// Divisions lists the 8 divisions.
var Divisions = []Division{
	{"dhaka", "Dhaka", "ঢাকা"},
	{"chattogram", "Chattogram", "চট্টগ্রাম"},
	{"rajshahi", "Rajshahi", "রাজশাহী"},
	{"khulna", "Khulna", "খুলনা"},
	{"barishal", "Barishal", "বরিশাল"},
	{"sylhet", "Sylhet", "সিলেট"},
	{"rangpur", "Rangpur", "রংপুর"},
	{"mymensingh", "Mymensingh", "ময়মনসিংহ"},
}

func dist(division, en, bn string) District {
	return District{ID: districtID(en), Name: en, NameBN: bn, Division: division}
}

// Districts lists the 64 districts grouped by division, in the order the page shows them.
var Districts = []District{
	dist("dhaka", "Dhaka", "ঢাকা"),
	dist("dhaka", "Faridpur", "ফরিদপুর"),
	dist("dhaka", "Gazipur", "গাজীপুর"),
	dist("dhaka", "Gopalganj", "গোপালগঞ্জ"),
	dist("dhaka", "Kishoreganj", "কিশোরগঞ্জ"),
	dist("dhaka", "Madaripur", "মাদারীপুর"),
	dist("dhaka", "Manikganj", "মানিকগঞ্জ"),
	dist("dhaka", "Munshiganj", "মুন্সীগঞ্জ"),
	dist("dhaka", "Narayanganj", "নারায়ণগঞ্জ"),
	dist("dhaka", "Narsingdi", "নরসিংদী"),
	dist("dhaka", "Rajbari", "রাজবাড়ী"),
	dist("dhaka", "Shariatpur", "শরীয়তপুর"),
	dist("dhaka", "Tangail", "টাঙ্গাইল"),
	dist("chattogram", "Bandarban", "বান্দরবান"),
	dist("chattogram", "Brahmanbaria", "ব্রাহ্মণবাড়িয়া"),
	dist("chattogram", "Chandpur", "চাঁদপুর"),
	dist("chattogram", "Chattogram", "চট্টগ্রাম"),
	dist("chattogram", "Cox's Bazar", "কক্সবাজার"),
	dist("chattogram", "Cumilla", "কুমিল্লা"),
	dist("chattogram", "Feni", "ফেনী"),
	dist("chattogram", "Khagrachhari", "খাগড়াছড়ি"),
	dist("chattogram", "Lakshmipur", "লক্ষ্মীপুর"),
	dist("chattogram", "Noakhali", "নোয়াখালী"),
	dist("chattogram", "Rangamati", "রাঙ্গামাটি"),
	dist("rajshahi", "Bogura", "বগুড়া"),
	dist("rajshahi", "Chapainawabganj", "চাঁপাইনবাবগঞ্জ"),
	dist("rajshahi", "Joypurhat", "জয়পুরহাট"),
	dist("rajshahi", "Naogaon", "নওগাঁ"),
	dist("rajshahi", "Natore", "নাটোর"),
	dist("rajshahi", "Pabna", "পাবনা"),
	dist("rajshahi", "Rajshahi", "রাজশাহী"),
	dist("rajshahi", "Sirajganj", "সিরাজগঞ্জ"),
	dist("khulna", "Bagerhat", "বাগেরহাট"),
	dist("khulna", "Chuadanga", "চুয়াডাঙ্গা"),
	dist("khulna", "Jashore", "যশোর"),
	dist("khulna", "Jhenaidah", "ঝিনাইদহ"),
	dist("khulna", "Khulna", "খুলনা"),
	dist("khulna", "Kushtia", "কুষ্টিয়া"),
	dist("khulna", "Magura", "মাগুরা"),
	dist("khulna", "Meherpur", "মেহেরপুর"),
	dist("khulna", "Narail", "নড়াইল"),
	dist("khulna", "Satkhira", "সাতক্ষীরা"),
	dist("barishal", "Barguna", "বরগুনা"),
	dist("barishal", "Barishal", "বরিশাল"),
	dist("barishal", "Bhola", "ভোলা"),
	dist("barishal", "Jhalokathi", "ঝালকাঠি"),
	dist("barishal", "Patuakhali", "পটুয়াখালী"),
	dist("barishal", "Pirojpur", "পিরোজপুর"),
	dist("sylhet", "Habiganj", "হবিগঞ্জ"),
	dist("sylhet", "Moulvibazar", "মৌলভীবাজার"),
	dist("sylhet", "Sunamganj", "সুনামগঞ্জ"),
	dist("sylhet", "Sylhet", "সিলেট"),
	dist("rangpur", "Dinajpur", "দিনাজপুর"),
	dist("rangpur", "Gaibandha", "গাইবান্ধা"),
	dist("rangpur", "Kurigram", "কুড়িগ্রাম"),
	dist("rangpur", "Lalmonirhat", "লালমনিরহাট"),
	dist("rangpur", "Nilphamari", "নীলফামারী"),
	dist("rangpur", "Panchagarh", "পঞ্চগড়"),
	dist("rangpur", "Rangpur", "রংপুর"),
	dist("rangpur", "Thakurgaon", "ঠাকুরগাঁও"),
	dist("mymensingh", "Jamalpur", "জামালপুর"),
	dist("mymensingh", "Mymensingh", "ময়মনসিংহ"),
	dist("mymensingh", "Netrokona", "নেত্রকোণা"),
	dist("mymensingh", "Sherpur", "শেরপুর"),
}

// districtAliases maps common alternative spellings (lower-case, letters only) to the canonical English name.
var districtAliases = map[string]string{
	"chittagong": "Chattogram", "ctg": "Chattogram", "comilla": "Cumilla", "barisal": "Barishal", "bogra": "Bogura",
	"jessore": "Jashore", "coxsbazar": "Cox's Bazar", "coxbazar": "Cox's Bazar", "coxsbazaar": "Cox's Bazar",
	"jhalakathi": "Jhalokathi", "jhalokati": "Jhalokathi", "jhalakati": "Jhalokathi", "maulvibazar": "Moulvibazar",
	"moulvibazar": "Moulvibazar", "maulvibazaar": "Moulvibazar", "netrakona": "Netrokona", "netrokona": "Netrokona",
	"nawabganj": "Chapainawabganj", "chapainawabganj": "Chapainawabganj", "chapainababganj": "Chapainawabganj",
	"brahmonbaria": "Brahmanbaria", "munshigonj": "Munshiganj", "narayangonj": "Narayanganj", "mymensing": "Mymensingh",
	"sirajgonj": "Sirajganj", "hobiganj": "Habiganj", "kishorganj": "Kishoreganj", "kishoregonj": "Kishoreganj",
	"laxmipur": "Lakshmipur", "lakshmipur": "Lakshmipur", "khagrachari": "Khagrachhari", "khagrachhari": "Khagrachhari",
	"khagrachori": "Khagrachhari", "gopalgonj": "Gopalganj", "thakurgoan": "Thakurgaon", "patuakhali": "Patuakhali",
	"shariatpur": "Shariatpur", "chuadanga": "Chuadanga", "jhenidah": "Jhenaidah", "naogoan": "Naogaon", "joypurhat": "Joypurhat",
	"jaipurhat": "Joypurhat", "panchagar": "Panchagarh", "nilphamari": "Nilphamari", "gaibanda": "Gaibandha", "rangamati": "Rangamati",
	"sherpur": "Sherpur", "narsingdi": "Narsingdi", "narshingdi": "Narsingdi", "manikgonj": "Manikganj", "gazipura": "Gazipur",
	"savar": "Dhaka", "dhaka city": "Dhaka",
}

var (
	districtOnce  sync.Once
	districtIndex map[string]District
)

func districtID(en string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(en) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// districtKey normalises free text for matching: lower-case, letters (any script) and digits only,
// with " district" / " zila" / " city" suffixes dropped.
func districtKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, suf := range []string{" district", " zila", " zilla", " jela", " city"} {
		s = strings.TrimSuffix(s, suf)
	}
	for _, suf := range []string{"জেলা", "সিটি"} { // Bangla "district", "city"
		s = strings.TrimSuffix(s, suf)
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.M, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildDistrictIndex() {
	districtIndex = make(map[string]District, len(Districts)*4)
	for _, d := range Districts {
		for _, k := range []string{d.ID, d.Name, d.NameBN} {
			districtIndex[districtKey(k)] = d
		}
	}
	for alias, canon := range districtAliases {
		for _, d := range Districts {
			if d.Name == canon {
				districtIndex[districtKey(alias)] = d
				break
			}
		}
	}
}

// LookupDistrict resolves an id, English or Bangla name, or common misspelling to a district.
func LookupDistrict(s string) (District, bool) {
	districtOnce.Do(buildDistrictIndex)
	if strings.TrimSpace(s) == "" {
		return District{}, false
	}
	d, ok := districtIndex[districtKey(s)]
	return d, ok
}

// DivisionName returns the English name of a division id.
func DivisionName(id string) string {
	for _, d := range Divisions {
		if d.ID == id {
			return d.Name
		}
	}
	return ""
}
