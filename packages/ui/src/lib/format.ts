/**
 * Money & date formatting for owletly.
 *
 * Money is always carried as integer minor units (paisa for BDT) — never floats (contract §5).
 * BDT uses the South-Asian (Indian) digit grouping: 1,23,45,678.90 — lakh / crore.
 */

/** ISO 4217 minor-unit exponents for currencies we expect to see. Default 2. */
const MINOR_EXPONENT: Record<string, number> = {
  BDT: 2,
  INR: 2,
  USD: 2,
  EUR: 2,
  GBP: 2,
  AED: 2,
  SAR: 2,
  MYR: 2,
  SGD: 2,
  JPY: 0,
  KRW: 0,
  KWD: 3,
  BHD: 3,
  OMR: 3,
}

const SYMBOL: Record<string, string> = {
  BDT: '৳',
  INR: '₹',
  USD: '$',
  EUR: '€',
  GBP: '£',
  JPY: '¥',
  // The other dollars carry their country, as CLDR writes them, so they never read as US$ (BUG-0466: billing sells in AUD).
  AUD: 'A$',
  NZD: 'NZ$',
  CAD: 'CA$',
  SGD: 'S$',
}

const BENGALI_DIGITS = ['০', '১', '২', '৩', '৪', '৫', '৬', '৭', '৮', '৯'] as const

export type Grouping = 'indian' | 'international'
export type Numerals = 'latn' | 'beng'

export interface MoneyFormatOptions {
  /** ISO 4217 code. Default BDT. */
  currency?: string
  /** Digit grouping. Default: indian for BDT/INR, international otherwise. */
  grouping?: Grouping
  /** Use Bengali digits (০-৯). Default latn. */
  numerals?: Numerals
  /** Show the fractional part. 'auto' hides ".00" for whole amounts. Default 'always'. */
  fraction?: 'always' | 'auto' | 'never'
  /** Show the currency symbol (or code when no symbol is known). Default true. */
  symbol?: boolean
  /** Prefix "+" for positive amounts (deltas). Default false. */
  signDisplay?: 'auto' | 'always'
}

export function minorExponent(currency: string): number {
  return MINOR_EXPONENT[currency.toUpperCase()] ?? 2
}

export function currencySymbol(currency: string): string {
  return SYMBOL[currency.toUpperCase()] ?? `${currency.toUpperCase()} `
}

/** Group an unsigned string of digits. */
export function groupDigits(digits: string, grouping: Grouping): string {
  if (digits.length <= 3) return digits
  const last3 = digits.slice(-3)
  let rest = digits.slice(0, -3)
  const size = grouping === 'indian' ? 2 : 3
  const parts: string[] = []
  while (rest.length > size) {
    parts.unshift(rest.slice(-size))
    rest = rest.slice(0, -size)
  }
  if (rest) parts.unshift(rest)
  return `${parts.join(',')},${last3}`
}

export function toBengaliDigits(s: string): string {
  return s.replace(/[0-9]/g, (d) => BENGALI_DIGITS[Number(d)] ?? d)
}

/** Integer minor units from number | bigint | string. Throws RangeError on NaN/Infinity or non-integer strings. */
export function toMinorBigInt(minor: number | bigint | string): bigint {
  if (typeof minor === 'bigint') return minor
  if (typeof minor === 'number') {
    if (!Number.isFinite(minor)) throw new RangeError(`money: non-finite minor amount ${minor}`)
    // Minor units must be integers; round defensively (never silently accept fractions of a paisa).
    return BigInt(Math.round(minor))
  }
  if (!/^-?\d+$/.test(minor.trim())) throw new RangeError(`money: invalid minor amount "${minor}"`)
  return BigInt(minor.trim())
}

/**
 * Format integer minor units as a currency string.
 * formatMoney(12345678) → "৳1,23,456.78"
 * formatMoney(-50000, { fraction: 'auto' }) → "-৳500"
 */
export function formatMoney(minor: number | bigint | string, opts: MoneyFormatOptions = {}): string {
  const currency = (opts.currency ?? 'BDT').toUpperCase()
  const exp = minorExponent(currency)
  const grouping: Grouping = opts.grouping ?? (currency === 'BDT' || currency === 'INR' ? 'indian' : 'international')
  const v = toMinorBigInt(minor)
  const neg = v < 0n
  const abs = neg ? -v : v
  const base = 10n ** BigInt(exp)
  const whole = abs / base
  const frac = abs % base
  let out = groupDigits(whole.toString(), grouping)
  const fractionMode = opts.fraction ?? 'always'
  if (exp > 0 && fractionMode !== 'never' && !(fractionMode === 'auto' && frac === 0n)) {
    out += `.${frac.toString().padStart(exp, '0')}`
  }
  if (opts.symbol !== false) out = currencySymbol(currency) + out
  if (neg) out = `-${out}`
  else if (opts.signDisplay === 'always' && abs !== 0n) out = `+${out}`
  if (opts.numerals === 'beng') out = toBengaliDigits(out)
  return out
}

/**
 * Compact money for tiles: ৳950, ৳12.5K, ৳4.2 lakh, ৳1.35 crore (BDT/INR) or K/M/B elsewhere.
 */
export function formatMoneyCompact(minor: number | bigint | string, opts: Pick<MoneyFormatOptions, 'currency' | 'numerals'> = {}): string {
  const currency = (opts.currency ?? 'BDT').toUpperCase()
  const exp = minorExponent(currency)
  const v = Number(toMinorBigInt(minor)) / 10 ** exp
  const neg = v < 0
  const a = Math.abs(v)
  const sym = currencySymbol(currency)
  const trim = (n: number, digits: number) => {
    const s = n.toFixed(digits)
    return s.includes('.') ? s.replace(/\.?0+$/, '') : s
  }
  let out: string
  if (currency === 'BDT' || currency === 'INR') {
    if (a >= 1e7) out = `${sym}${trim(a / 1e7, 2)} crore`
    else if (a >= 1e5) out = `${sym}${trim(a / 1e5, 2)} lakh`
    else if (a >= 1e3) out = `${sym}${trim(a / 1e3, 1)}K`
    else out = `${sym}${trim(a, 0)}`
  } else {
    if (a >= 1e9) out = `${sym}${trim(a / 1e9, 2)}B`
    else if (a >= 1e6) out = `${sym}${trim(a / 1e6, 2)}M`
    else if (a >= 1e3) out = `${sym}${trim(a / 1e3, 1)}K`
    else out = `${sym}${trim(a, 0)}`
  }
  if (neg) out = `-${out}`
  return opts.numerals === 'beng' ? toBengaliDigits(out) : out
}

/** Compact plain number: 1,284 · 12.9K · 4.2M (international). */
export function formatCompactNumber(n: number): string {
  const a = Math.abs(n)
  const sign = n < 0 ? '-' : ''
  const trim = (x: number) => x.toFixed(1).replace(/\.0$/, '')
  if (a >= 1e9) return `${sign}${trim(a / 1e9)}B`
  if (a >= 1e6) return `${sign}${trim(a / 1e6)}M`
  if (a >= 1e4) return `${sign}${trim(a / 1e3)}K`
  return `${sign}${groupDigits(Math.round(a).toString(), 'international')}`
}

/** Parse a user-typed major-unit amount ("1,234.5") into minor units. Returns null when invalid. */
export function parseMoneyInput(input: string, currency = 'BDT'): bigint | null {
  const exp = minorExponent(currency)
  const s = input.replace(/[,\s৳$₹€£]/g, '').replace(/[০-৯]/g, (d) => String(BENGALI_DIGITS.indexOf(d as (typeof BENGALI_DIGITS)[number])))
  const m = /^(-)?(\d+)(?:\.(\d+))?$/.exec(s)
  if (!m) return null
  const frac = (m[3] ?? '').padEnd(exp, '0')
  if (frac.length > exp) return null
  const v = BigInt((m[2] ?? '0') + frac)
  return m[1] ? -v : v
}

// ───────────────────────────── Dates ─────────────────────────────

export const DHAKA_TZ = 'Asia/Dhaka'

export type DateStyle = 'date' | 'datetime' | 'time' | 'relative' | 'iso'

const fmtCache = new Map<string, Intl.DateTimeFormat>()
function dtf(locale: string, options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = locale + JSON.stringify(options)
  let f = fmtCache.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat(locale, options)
    fmtCache.set(key, f)
  }
  return f
}

export function toDate(value: Date | string | number): Date {
  return value instanceof Date ? value : new Date(value)
}

/**
 * Bengali names the time of day, never AM/PM (BUG-0458): Intl's day periods for `bn`, which are CLDR's (ভোর 04–06,
 * সকাল 06–12, দুপুর 12–16, বিকাল 16–18, সন্ধ্যা 18–20, রাত্রি 20–04), in the everyday চলিত spelling the brand writes
 * (brand guidelines §8.3, §8.4). So 3:04 pm is "৩:০৪ দুপুর" and 5:04 pm "৫:০৪ বিকেল".
 */
const BN_DAY_PERIOD: Record<string, string> = { বিকাল: 'বিকেল', রাত্রি: 'রাত' }

/** A 12-hour clock: "3:04 pm" in English, "৩:০৪ দুপুর" in Bengali. */
function clock(locale: string, options: Intl.DateTimeFormatOptions, d: Date): string {
  if (!/^bn(-|$)/i.test(locale)) return dtf(locale, { ...options, hour12: true }).format(d)
  return dtf(locale, { ...options, hour12: true, dayPeriod: 'short' })
    .formatToParts(d)
    .map((p) => (p.type === 'dayPeriod' ? (BN_DAY_PERIOD[p.value] ?? p.value) : p.value))
    .join('')
}

/**
 * Format a timestamp in Asia/Dhaka (UTC+6, no DST).
 * 'date' → 17 Nov 2026 · 'datetime' → 17 Nov 2026, 3:04 pm · 'time' → 3:04 pm
 * Bengali (`bn-BD`): '৩:০৪ দুপুর', '৫:০৪ বিকেল', with Bengali digits and the time of day in words (BN_DAY_PERIOD).
 */
export function formatDateTime(
  value: Date | string | number,
  style: Exclude<DateStyle, 'relative'> = 'datetime',
  opts: { locale?: string; timeZone?: string } = {},
): string {
  const d = toDate(value)
  if (Number.isNaN(d.getTime())) return '—'
  const locale = opts.locale ?? 'en-GB'
  const timeZone = opts.timeZone ?? DHAKA_TZ
  if (style === 'iso') {
    // ISO-8601 with the +06:00 offset for Dhaka
    const p = Object.fromEntries(
      dtf('en-CA', {
        timeZone,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hourCycle: 'h23',
      })
        .formatToParts(d)
        .map((x) => [x.type, x.value]),
    )
    const offset = timeZone === DHAKA_TZ ? '+06:00' : ''
    return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}:${p.second}${offset}`
  }
  const base: Intl.DateTimeFormatOptions = { timeZone }
  if (style === 'date') return dtf(locale, { ...base, day: 'numeric', month: 'short', year: 'numeric' }).format(d)
  if (style === 'time') return clock(locale, { ...base, hour: 'numeric', minute: '2-digit' }, d)
  return clock(locale, { ...base, day: 'numeric', month: 'short', year: 'numeric', hour: 'numeric', minute: '2-digit' }, d)
}

/** "just now", "5 min ago", "in 2 h", "3 days ago" — falls back to a date past 30 days. */
export function formatRelative(value: Date | string | number, now: Date = new Date()): string {
  const d = toDate(value)
  const diff = d.getTime() - now.getTime()
  const abs = Math.abs(diff)
  const s = Math.round(abs / 1000)
  const fut = diff > 0
  const say = (n: number, unit: string) => (fut ? `in ${n} ${unit}` : `${n} ${unit} ago`)
  if (s < 45) return 'just now'
  const m = Math.round(s / 60)
  if (m < 60) return say(m, 'min')
  const h = Math.round(m / 60)
  if (h < 24) return say(h, 'h')
  const days = Math.round(h / 24)
  if (days <= 30) return say(days, days === 1 ? 'day' : 'days')
  return formatDateTime(d, 'date')
}

/** Percent delta for stat tiles: 0.124 → "+12.4%" */
export function formatPercent(fraction: number, digits = 1, signed = false): string {
  const v = (fraction * 100).toFixed(digits).replace(/\.0+$/, '')
  return `${signed && fraction > 0 ? '+' : ''}${v}%`
}
