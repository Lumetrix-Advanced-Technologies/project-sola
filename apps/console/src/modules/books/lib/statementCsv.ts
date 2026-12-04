/**
 * Bank and wallet statement files → statement lines. The API takes JSON lines; banks and bKash/Nagad
 * merchant portals export CSV, so the CSV is read here and previewed before anything is sent.
 *
 * Recognised columns (case-insensitive, first matching header wins):
 *   date        date, txn date, transaction date, value date, posting date
 *   amount      amount, signed amount   (+ money in, − money out)
 *   or split    debit / withdrawal / money out  and  credit / deposit / money in
 *   ref         ref, reference, trxid, trx id, transaction id, cheque no
 *   description description, details, narration, particulars, remarks
 *   partner     partner, name, counterparty, payee, sender
 *   external_id external id, id, unique id, transaction id (also used as ref when there is no ref column)
 */
import type { StatementLineInput } from '@owletly/sdk/modules/books'
import { signedAmountToMinor } from './amounts'
import { isDateString } from './dates'

export interface ParsedStatement {
  lines: StatementLineInput[]
  /** Row number (1-based, counting the header) → what is wrong with it. */
  errors: { row: number; message: string }[]
  columns: string[]
}

/** RFC 4180-ish CSV: quotes, doubled quotes, commas and newlines inside quotes, CRLF. */
export function parseCsv(text: string): string[][] {
  const rows: string[][] = []
  let row: string[] = []
  let cell = ''
  let quoted = false
  const s = text.charCodeAt(0) === 0xfeff ? text.slice(1) : text
  for (let i = 0; i < s.length; i++) {
    const ch = s[i]!
    if (quoted) {
      if (ch === '"') {
        if (s[i + 1] === '"') {
          cell += '"'
          i++
        } else quoted = false
      } else cell += ch
      continue
    }
    if (ch === '"') quoted = true
    else if (ch === ',') {
      row.push(cell)
      cell = ''
    } else if (ch === '\n' || ch === '\r') {
      if (ch === '\r' && s[i + 1] === '\n') i++
      row.push(cell)
      rows.push(row)
      row = []
      cell = ''
    } else cell += ch
  }
  if (cell !== '' || row.length) {
    row.push(cell)
    rows.push(row)
  }
  return rows.filter((r) => r.some((c) => c.trim() !== ''))
}

const MONTHS: Record<string, number> = {
  jan: 1,
  feb: 2,
  mar: 3,
  apr: 4,
  may: 5,
  jun: 6,
  jul: 7,
  aug: 8,
  sep: 9,
  oct: 10,
  nov: 11,
  dec: 12,
}

/** "2026-11-05", "05/11/2026", "05-11-2026", "5.11.2026", "05 Nov 2026", "05-Nov-26" → "2026-11-05" (day first, as in Bangladesh). */
export function normaliseDate(input: string): string | null {
  const s = input
    .trim()
    .split(/[ T]\d{1,2}:\d{2}/)[0]!
    .trim()
  if (isDateString(s)) return s
  let m = /^(\d{1,2})[/.-](\d{1,2})[/.-](\d{2}|\d{4})$/.exec(s)
  if (m) return build(m[3]!, Number(m[2]), Number(m[1]))
  m = /^(\d{1,2})[\s-]([A-Za-z]{3})[A-Za-z]*[\s-,]+(\d{2}|\d{4})$/.exec(s)
  if (m && MONTHS[m[2]!.toLowerCase()]) return build(m[3]!, MONTHS[m[2]!.toLowerCase()]!, Number(m[1]))
  return null
}

function build(y: string, month: number, day: number): string | null {
  const year = y.length === 2 ? 2000 + Number(y) : Number(y)
  const d = `${year}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`
  return isDateString(d) ? d : null
}

const COLS = {
  date: ['date', 'txn date', 'transaction date', 'value date', 'posting date', 'trans date'],
  amount: ['amount', 'signed amount', 'net amount'],
  debit: ['debit', 'withdrawal', 'withdrawals', 'money out', 'dr', 'paid out'],
  credit: ['credit', 'deposit', 'deposits', 'money in', 'cr', 'paid in'],
  ref: ['ref', 'reference', 'trxid', 'trx id', 'cheque no', 'cheque', 'ref no'],
  description: ['description', 'details', 'narration', 'particulars', 'remarks', 'memo'],
  partner: ['partner', 'name', 'counterparty', 'payee', 'sender', 'receiver'],
  external_id: ['external id', 'external_id', 'id', 'unique id', 'transaction id', 'txn id'],
} as const

function find(header: string[], names: readonly string[]): number {
  const h = header.map((x) => x.trim().toLowerCase().replace(/[_]+/g, ' '))
  for (const n of names) {
    const i = h.indexOf(n)
    if (i >= 0) return i
  }
  return -1
}

/** CSV text → lines and per-row problems. Nothing is dropped silently: a bad row is reported. */
export function parseStatementCsv(text: string): ParsedStatement {
  const rows = parseCsv(text)
  if (rows.length === 0)
    return {
      lines: [],
      errors: [{ row: 1, message: 'The file is empty.' }],
      columns: [],
    }
  const header = rows[0]!
  const idx = Object.fromEntries(Object.entries(COLS).map(([k, names]) => [k, find(header, names)])) as Record<keyof typeof COLS, number>
  const errors: ParsedStatement['errors'] = []
  if (idx.date < 0)
    errors.push({
      row: 1,
      message: 'No date column (expected a header such as “Date”).',
    })
  if (idx.amount < 0 && idx.debit < 0 && idx.credit < 0)
    errors.push({
      row: 1,
      message: 'No amount column (“Amount”, or “Debit” and “Credit”).',
    })
  if (errors.length) return { lines: [], errors, columns: header }
  const refCol = idx.ref >= 0 ? idx.ref : -1
  const extCol = idx.external_id >= 0 && idx.external_id !== refCol ? idx.external_id : -1
  const lines: StatementLineInput[] = []
  rows.slice(1).forEach((r, k) => {
    const rowNo = k + 2
    const get = (i: number) => (i >= 0 ? (r[i] ?? '').trim() : '')
    const date = normaliseDate(get(idx.date))
    if (!date) {
      errors.push({ row: rowNo, message: `“${get(idx.date)}” is not a date.` })
      return
    }
    let amount: number | null
    if (idx.amount >= 0 && get(idx.amount)) amount = signedAmountToMinor(get(idx.amount).replace(/^\((.*)\)$/, '-$1'))
    else {
      const out = get(idx.debit) ? signedAmountToMinor(get(idx.debit)) : 0
      const inn = get(idx.credit) ? signedAmountToMinor(get(idx.credit)) : 0
      amount = out === null || inn === null ? null : Math.abs(inn) - Math.abs(out)
    }
    if (amount === null) {
      errors.push({ row: rowNo, message: 'The amount is not a number.' })
      return
    }
    if (amount === 0) {
      errors.push({ row: rowNo, message: 'The amount is zero.' })
      return
    }
    const line: StatementLineInput = { date, amount_minor: amount }
    const ref = get(refCol)
    const desc = get(idx.description)
    const partner = get(idx.partner)
    const ext = get(extCol)
    if (ref) line.ref = ref.slice(0, 200)
    if (desc) line.description = desc.slice(0, 500)
    if (partner) line.partner_name = partner.slice(0, 200)
    if (ext || ref) line.external_id = (ext || ref).slice(0, 120)
    lines.push(line)
  })
  return { lines, errors, columns: header }
}

/** JSON lines (one object per line, "#" comments) → lines, for the preview of the server's own format. */
export function parseJsonl(text: string): ParsedStatement {
  const lines: StatementLineInput[] = []
  const errors: ParsedStatement['errors'] = []
  text.split(/\r?\n/).forEach((raw, i) => {
    const s = raw.trim()
    if (!s || s.startsWith('#')) return
    try {
      const o = JSON.parse(s) as Partial<StatementLineInput>
      if (!o || typeof o !== 'object' || typeof o.date !== 'string' || typeof o.amount_minor !== 'number' || !Number.isInteger(o.amount_minor)) {
        errors.push({
          row: i + 1,
          message: 'Needs "date" (YYYY-MM-DD) and an integer "amount_minor".',
        })
        return
      }
      lines.push(o as StatementLineInput)
    } catch {
      errors.push({ row: i + 1, message: 'Not valid JSON.' })
    }
  })
  return { lines, errors, columns: [] }
}
