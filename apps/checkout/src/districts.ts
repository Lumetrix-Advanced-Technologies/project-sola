/** The 64 districts of Bangladesh, grouped by division (English + Bengali names). */
export interface District {
  id: string
  en: string
  bn: string
  division: string
}

export interface Division {
  id: string
  en: string
  bn: string
}

export const DIVISIONS: Division[] = [
  { id: 'dhaka', en: 'Dhaka', bn: 'ঢাকা' },
  { id: 'chattogram', en: 'Chattogram', bn: 'চট্টগ্রাম' },
  { id: 'rajshahi', en: 'Rajshahi', bn: 'রাজশাহী' },
  { id: 'khulna', en: 'Khulna', bn: 'খুলনা' },
  { id: 'barishal', en: 'Barishal', bn: 'বরিশাল' },
  { id: 'sylhet', en: 'Sylhet', bn: 'সিলেট' },
  { id: 'rangpur', en: 'Rangpur', bn: 'রংপুর' },
  { id: 'mymensingh', en: 'Mymensingh', bn: 'ময়মনসিংহ' },
]

const d = (division: string, en: string, bn: string): District => ({
  id: en.toLowerCase().replace(/[^a-z]+/g, '-'),
  en,
  bn,
  division,
})

export const DISTRICTS: District[] = [
  d('dhaka', 'Dhaka', 'ঢাকা'),
  d('dhaka', 'Faridpur', 'ফরিদপুর'),
  d('dhaka', 'Gazipur', 'গাজীপুর'),
  d('dhaka', 'Gopalganj', 'গোপালগঞ্জ'),
  d('dhaka', 'Kishoreganj', 'কিশোরগঞ্জ'),
  d('dhaka', 'Madaripur', 'মাদারীপুর'),
  d('dhaka', 'Manikganj', 'মানিকগঞ্জ'),
  d('dhaka', 'Munshiganj', 'মুন্সীগঞ্জ'),
  d('dhaka', 'Narayanganj', 'নারায়ণগঞ্জ'),
  d('dhaka', 'Narsingdi', 'নরসিংদী'),
  d('dhaka', 'Rajbari', 'রাজবাড়ী'),
  d('dhaka', 'Shariatpur', 'শরীয়তপুর'),
  d('dhaka', 'Tangail', 'টাঙ্গাইল'),
  d('chattogram', 'Bandarban', 'বান্দরবান'),
  d('chattogram', 'Brahmanbaria', 'ব্রাহ্মণবাড়িয়া'),
  d('chattogram', 'Chandpur', 'চাঁদপুর'),
  d('chattogram', 'Chattogram', 'চট্টগ্রাম'),
  d('chattogram', "Cox's Bazar", 'কক্সবাজার'),
  d('chattogram', 'Cumilla', 'কুমিল্লা'),
  d('chattogram', 'Feni', 'ফেনী'),
  d('chattogram', 'Khagrachhari', 'খাগড়াছড়ি'),
  d('chattogram', 'Lakshmipur', 'লক্ষ্মীপুর'),
  d('chattogram', 'Noakhali', 'নোয়াখালী'),
  d('chattogram', 'Rangamati', 'রাঙ্গামাটি'),
  d('rajshahi', 'Bogura', 'বগুড়া'),
  d('rajshahi', 'Chapainawabganj', 'চাঁপাইনবাবগঞ্জ'),
  d('rajshahi', 'Joypurhat', 'জয়পুরহাট'),
  d('rajshahi', 'Naogaon', 'নওগাঁ'),
  d('rajshahi', 'Natore', 'নাটোর'),
  d('rajshahi', 'Pabna', 'পাবনা'),
  d('rajshahi', 'Rajshahi', 'রাজশাহী'),
  d('rajshahi', 'Sirajganj', 'সিরাজগঞ্জ'),
  d('khulna', 'Bagerhat', 'বাগেরহাট'),
  d('khulna', 'Chuadanga', 'চুয়াডাঙ্গা'),
  d('khulna', 'Jashore', 'যশোর'),
  d('khulna', 'Jhenaidah', 'ঝিনাইদহ'),
  d('khulna', 'Khulna', 'খুলনা'),
  d('khulna', 'Kushtia', 'কুষ্টিয়া'),
  d('khulna', 'Magura', 'মাগুরা'),
  d('khulna', 'Meherpur', 'মেহেরপুর'),
  d('khulna', 'Narail', 'নড়াইল'),
  d('khulna', 'Satkhira', 'সাতক্ষীরা'),
  d('barishal', 'Barguna', 'বরগুনা'),
  d('barishal', 'Barishal', 'বরিশাল'),
  d('barishal', 'Bhola', 'ভোলা'),
  d('barishal', 'Jhalokathi', 'ঝালকাঠি'),
  d('barishal', 'Patuakhali', 'পটুয়াখালী'),
  d('barishal', 'Pirojpur', 'পিরোজপুর'),
  d('sylhet', 'Habiganj', 'হবিগঞ্জ'),
  d('sylhet', 'Moulvibazar', 'মৌলভীবাজার'),
  d('sylhet', 'Sunamganj', 'সুনামগঞ্জ'),
  d('sylhet', 'Sylhet', 'সিলেট'),
  d('rangpur', 'Dinajpur', 'দিনাজপুর'),
  d('rangpur', 'Gaibandha', 'গাইবান্ধা'),
  d('rangpur', 'Kurigram', 'কুড়িগ্রাম'),
  d('rangpur', 'Lalmonirhat', 'লালমনিরহাট'),
  d('rangpur', 'Nilphamari', 'নীলফামারী'),
  d('rangpur', 'Panchagarh', 'পঞ্চগড়'),
  d('rangpur', 'Rangpur', 'রংপুর'),
  d('rangpur', 'Thakurgaon', 'ঠাকুরগাঁও'),
  d('mymensingh', 'Jamalpur', 'জামালপুর'),
  d('mymensingh', 'Mymensingh', 'ময়মনসিংহ'),
  d('mymensingh', 'Netrokona', 'নেত্রকোণা'),
  d('mymensingh', 'Sherpur', 'শেরপুর'),
]

export function districtById(id: string): District | undefined {
  return DISTRICTS.find((x) => x.id === id)
}
