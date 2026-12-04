/**
 * Small pure helpers shared by the sales and CRM screens (phones, districts, Bengali text, rates).
 * Money and dates go through @owletly/ui (<Money>, <DateTime>), never through these.
 */

const BENGALI = /[ঀ-৿]/

/** True when the string carries Bengali script (it then needs lang="bn" and ≥ 14 px). */
export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && BENGALI.test(s))
}

/**
 * "+8801711500001" → "01711-500001" (how merchants read and type BD mobiles). Anything that is not a
 * BD mobile is returned unchanged. Phones always stay in Latin digits (they are copied into apps).
 */
export function formatPhone(phone: string | null | undefined): string {
  if (!phone) return ''
  const m = /^\+?880(1\d{9})$/.exec(phone.replace(/[\s-]/g, ''))
  if (!m) return phone
  const local = `0${m[1]!}`
  return `${local.slice(0, 5)}-${local.slice(5)}`
}

/** Digits a person might type for a phone search ("017115", "+880 1711…"); null when it is not phone-like. */
export function phoneDigits(q: string): string | null {
  const d = q.replace(/[\s\-+()]/g, '')
  return /^\d{4,}$/.test(d) ? d : null
}

const DISTRICT_SUFFIX = /\s+(district|city|zila|zilla|jela|sadar)$/i

/** Normalised district for zone matching, mirroring sales (case-insensitive, suffixes ignored). */
export function normDistrict(d: string | null | undefined): string {
  return (d ?? '').trim().replace(DISTRICT_SUFFIX, '').toLowerCase()
}

/** Is the district charged the inside-Dhaka rate under the tenant's `inside_dhaka_districts` setting? */
export function isInsideDhaka(district: string | null | undefined, insideDistricts: readonly string[]): boolean {
  const d = normDistrict(district)
  if (!d) return false
  return insideDistricts.some((x) => normDistrict(x) === d)
}

/** Basis points (10000 = 100 %) → "92%"; null → "—". */
export function bpPercent(bp: number | null | undefined, digits = 0): string {
  if (bp === null || bp === undefined) return '—'
  return `${(bp / 100).toFixed(digits)}%`
}

/** Fraction (0–1) → "92%"; null → "—". */
export function fractionPercent(f: number | null | undefined, digits = 0): string {
  if (f === null || f === undefined || Number.isNaN(f)) return '—'
  return `${(f * 100).toFixed(digits)}%`
}

/** "2" / "1.50" → "2" / "1.5" for display. */
export function formatQty(q: string | number): string {
  const n = Number(q)
  if (!Number.isFinite(n)) return String(q)
  return Number.isInteger(n) ? n.toLocaleString('en-IN') : String(n)
}

/** Taka string typed by a person ("1,450", "1450.50", "৳ 70") → integer paisa, or null when invalid/empty. */
export function takaToMinor(input: string): number | null {
  const s = input.replace(/[৳,\s]/g, '').replace(/[০-৯]/g, (d) => String('০১২৩৪৫৬৭৮৯'.indexOf(d)))
  if (!s) return null
  if (!/^\d+(\.\d{1,2})?$/.test(s)) return null
  const [whole, frac = ''] = s.split('.')
  return Number(whole) * 100 + Number(frac.padEnd(2, '0'))
}

/** Integer paisa → editable taka string ("1450", "1450.5"). */
export function minorToTaka(minor: number | null | undefined): string {
  if (minor === null || minor === undefined) return ''
  const whole = Math.trunc(minor / 100)
  const frac = Math.abs(minor % 100)
  return frac ? `${whole}.${String(frac).padStart(2, '0').replace(/0$/, '')}` : String(whole)
}

/** "risk:high" → "Risk: high"; "eid-2026" → "eid-2026" (tags stay as typed, except the system prefix). */
export function tagLabel(tag: string): string {
  if (tag.startsWith('risk:')) return `Risk ${tag.slice(5)}`
  return tag
}

/** Tags as the server normalises them: lower-case, spaces → "-", no commas or quotes, ≤ 50 chars. */
export function normTag(t: string): string {
  return t
    .trim()
    .toLowerCase()
    .replace(/["',]/g, '')
    .replace(/\s+/g, '-')
    .slice(0, 50)
}

/** Today's date in Asia/Dhaka as YYYY-MM-DD. */
export function dhakaToday(now: Date = new Date()): string {
  return new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Dhaka', year: 'numeric', month: '2-digit', day: '2-digit' }).format(now)
}

/** Add days to a YYYY-MM-DD date (calendar arithmetic, no time zone drift). */
export function addDays(ymd: string, days: number): string {
  const [y, m, d] = ymd.split('-').map(Number)
  const t = new Date(Date.UTC(y!, (m ?? 1) - 1, d ?? 1) + days * 86_400_000)
  return t.toISOString().slice(0, 10)
}

/** A Dhaka-local "YYYY-MM-DDTHH:mm" (datetime-local input) → RFC 3339 instant. */
export function dhakaLocalToIso(local: string): string | null {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(local)) return null
  return new Date(`${local}:00+06:00`).toISOString()
}

/** RFC 3339 instant → Dhaka-local "YYYY-MM-DDTHH:mm" for a datetime-local input. */
export function isoToDhakaLocal(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const t = new Date(d.getTime() + 6 * 3_600_000)
  return t.toISOString().slice(0, 16)
}

/**
 * The 64 districts of Bangladesh (English spelling as couriers use it), for address pickers and segment
 * rules. Static reference data, not demo data.
 */
export const BD_DISTRICTS = [
  'Bagerhat', 'Bandarban', 'Barguna', 'Barishal', 'Bhola', 'Bogura', 'Brahmanbaria', 'Chandpur', 'Chapai Nawabganj',
  'Chattogram', 'Chuadanga', "Cox's Bazar", 'Cumilla', 'Dhaka', 'Dinajpur', 'Faridpur', 'Feni', 'Gaibandha', 'Gazipur',
  'Gopalganj', 'Habiganj', 'Jamalpur', 'Jashore', 'Jhalokati', 'Jhenaidah', 'Joypurhat', 'Khagrachhari', 'Khulna',
  'Kishoreganj', 'Kurigram', 'Kushtia', 'Lakshmipur', 'Lalmonirhat', 'Madaripur', 'Magura', 'Manikganj', 'Meherpur',
  'Moulvibazar', 'Munshiganj', 'Mymensingh', 'Naogaon', 'Narail', 'Narayanganj', 'Narsingdi', 'Natore', 'Netrokona',
  'Nilphamari', 'Noakhali', 'Pabna', 'Panchagarh', 'Patuakhali', 'Pirojpur', 'Rajbari', 'Rajshahi', 'Rangamati',
  'Rangpur', 'Satkhira', 'Shariatpur', 'Sherpur', 'Sirajganj', 'Sunamganj', 'Sylhet', 'Tangail', 'Thakurgaon',
] as const

/** District → division (for addresses the courier needs). */
export const DISTRICT_DIVISION: Record<string, string> = Object.fromEntries(
  (
    [
      ['Barishal', ['Barguna', 'Barishal', 'Bhola', 'Jhalokati', 'Patuakhali', 'Pirojpur']],
      ['Chattogram', ['Bandarban', 'Brahmanbaria', 'Chandpur', 'Chattogram', 'Cumilla', "Cox's Bazar", 'Feni', 'Khagrachhari', 'Lakshmipur', 'Noakhali', 'Rangamati']],
      ['Dhaka', ['Dhaka', 'Faridpur', 'Gazipur', 'Gopalganj', 'Kishoreganj', 'Madaripur', 'Manikganj', 'Munshiganj', 'Narayanganj', 'Narsingdi', 'Rajbari', 'Shariatpur', 'Tangail']],
      ['Khulna', ['Bagerhat', 'Chuadanga', 'Jashore', 'Jhenaidah', 'Khulna', 'Kushtia', 'Magura', 'Meherpur', 'Narail', 'Satkhira']],
      ['Mymensingh', ['Jamalpur', 'Mymensingh', 'Netrokona', 'Sherpur']],
      ['Rajshahi', ['Bogura', 'Chapai Nawabganj', 'Joypurhat', 'Naogaon', 'Natore', 'Pabna', 'Rajshahi', 'Sirajganj']],
      ['Rangpur', ['Dinajpur', 'Gaibandha', 'Kurigram', 'Lalmonirhat', 'Nilphamari', 'Panchagarh', 'Rangpur', 'Thakurgaon']],
      ['Sylhet', ['Habiganj', 'Moulvibazar', 'Sunamganj', 'Sylhet']],
    ] as const
  ).flatMap(([div, ds]) => ds.map((d) => [d, div] as const)),
)

const SHORT_STAMP = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Dhaka', day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit', hour12: true })
const SHORT_DAY = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Dhaka', day: 'numeric', month: 'short' })

/** "25 Nov, 5:02 pm" in Asia/Dhaka (dense timelines; the full date is on hover via <DateTime>). */
export function shortStamp(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : SHORT_STAMP.format(d)
}

/** "2026-11-27" (a Dhaka calendar day) → "27 Nov". */
export function shortDay(ymd: string | null | undefined): string {
  if (!ymd) return ''
  const d = new Date(`${ymd.slice(0, 10)}T12:00:00+06:00`)
  return Number.isNaN(d.getTime()) ? ymd : SHORT_DAY.format(d)
}
