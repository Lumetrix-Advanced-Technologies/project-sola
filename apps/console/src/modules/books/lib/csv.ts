/**
 * CSV export for books reports. Money goes out as plain major units with two decimals ("1234.50", no ৳, no
 * grouping) so spreadsheets read it as a number; a UTF-8 BOM keeps Bengali account names intact in Excel.
 */

export type CsvCell = string | number | boolean | null | undefined
export type CsvRow = CsvCell[]

/** Minor units → "1234.50" / "-0.05" (exact, via bigint; never floats). */
export function minorToCsv(minor: number | bigint | null | undefined): string {
  if (minor === null || minor === undefined) return ''
  const v = typeof minor === 'bigint' ? minor : BigInt(Math.round(minor))
  const neg = v < 0n
  const abs = neg ? -v : v
  const whole = abs / 100n
  const frac = (abs % 100n).toString().padStart(2, '0')
  return `${neg ? '-' : ''}${whole}.${frac}`
}

function cell(v: CsvCell): string {
  if (v === null || v === undefined) return ''
  let s = typeof v === 'string' ? v : String(v)
  // Formula injection guard: a leading =, +, -, @ in a text cell would run in a spreadsheet. Numbers we
  // generate ourselves ("-12.50") are safe; text that only looks numeric is left alone.
  if (typeof v === 'string' && /^[=+\-@\t\r]/.test(s) && !/^-?\d+(\.\d+)?$/.test(s)) s = `'${s}`
  return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
}

export function toCsv(rows: CsvRow[]): string {
  return rows.map((r) => r.map(cell).join(',')).join('\r\n')
}

/** "trial-balance_2026-07-01_2026-11-28.csv" */
export function csvFilename(report: string, ...parts: string[]): string {
  const safe = [report, ...parts].map((p) => p.replace(/[^\w.-]+/g, '-')).filter(Boolean)
  return `${safe.join('_')}.csv`
}

/** Triggers a browser download of the rows. */
export function downloadCsv(filename: string, rows: CsvRow[]): void {
  const blob = new Blob([String.fromCharCode(0xfeff), toCsv(rows)], {
    type: 'text/csv;charset=utf-8',
  })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
