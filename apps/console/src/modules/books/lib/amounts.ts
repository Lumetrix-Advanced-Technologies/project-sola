import { parseMoneyInput } from '@owletly/ui'

/**
 * Amount inputs: people type major units ("1,450", "1450.5", "১৪৫০"); the API wants integer paisa.
 * Kept as strings while editing so a half-typed "12." is not reformatted under the cursor.
 */

/** Minor units from a typed amount; null when empty or not a number, never negative here. */
export function amountToMinor(input: string): number | null {
  const s = input.trim()
  if (!s) return null
  const v = parseMoneyInput(s)
  if (v === null || v < 0n) return null
  if (v > BigInt(Number.MAX_SAFE_INTEGER)) return null
  return Number(v)
}

/** Signed variant for statement lines ("-1,200" = money out). */
export function signedAmountToMinor(input: string): number | null {
  const s = input.trim()
  if (!s) return null
  const v = parseMoneyInput(s)
  if (v === null || v > BigInt(Number.MAX_SAFE_INTEGER) || v < -BigInt(Number.MAX_SAFE_INTEGER)) return null
  return Number(v)
}

/** Minor → editable major string ("145000" → "1450.00", 0 → ""). */
export function minorToInput(minor: number | null | undefined): string {
  if (!minor) return ''
  const neg = minor < 0
  const a = Math.abs(minor)
  return `${neg ? '-' : ''}${Math.floor(a / 100)}.${String(a % 100).padStart(2, '0')}`
}

export interface DraftLine {
  key: string
  account_id: string
  debit: string
  credit: string
  description: string
  partner_name: string
}

export interface Balance {
  debit: number
  credit: number
  /** debit − credit */
  diff: number
  balanced: boolean
  /** Lines with an account and exactly one positive side. */
  usable: number
  /** Index → problem for that line ("both", "amount", "account"). */
  issues: Map<number, 'both' | 'amount' | 'account' | 'invalid'>
}

/** Live debit/credit check for the manual entry form. */
export function balanceOf(lines: readonly DraftLine[]): Balance {
  let debit = 0
  let credit = 0
  let usable = 0
  const issues: Balance['issues'] = new Map()
  lines.forEach((l, i) => {
    const touched = Boolean(l.account_id || l.debit.trim() || l.credit.trim() || l.description.trim())
    if (!touched) return
    const d = l.debit.trim() ? amountToMinor(l.debit) : 0
    const c = l.credit.trim() ? amountToMinor(l.credit) : 0
    if (d === null || c === null) {
      issues.set(i, 'invalid')
      return
    }
    debit += d
    credit += c
    if (d > 0 && c > 0) issues.set(i, 'both')
    else if (d === 0 && c === 0) issues.set(i, 'amount')
    else if (!l.account_id) issues.set(i, 'account')
    else usable++
  })
  const diff = debit - credit
  return {
    debit,
    credit,
    diff,
    balanced: diff === 0 && debit > 0,
    usable,
    issues,
  }
}
