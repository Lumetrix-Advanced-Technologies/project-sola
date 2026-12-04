import { describe, expect, it } from 'vitest'
import type { AccountView } from '@owletly/sdk/modules/books'
import { addDays, addMonths, daysBetween, endOfMonth, formatBizDate, isDateString, rangePresets, startOfMonth, todayDhaka } from './dates'
import { minorToCsv, toCsv } from './csv'
import { buildAccountTree, flattenTree, parentIds } from './tree'
import { amountToMinor, balanceOf, minorToInput, signedAmountToMinor, type DraftLine } from './amounts'
import { formatRate, mushakNote, createdByLabel } from './labels'
import { fieldLabel } from './problem'
import { hasPermission } from './permissions'
import { divRound, lineFigures, parseQty } from './invoiceMath'
import { normaliseDate, parseJsonl, parseStatementCsv } from './statementCsv'

describe('dates', () => {
  it('uses the Dhaka calendar day', () => {
    // 20:30 UTC is 02:30 the next day in Dhaka
    expect(todayDhaka(new Date('2026-11-27T20:30:00Z'))).toBe('2026-11-28')
    expect(todayDhaka(new Date('2026-11-27T17:59:00Z'))).toBe('2026-11-27')
  })
  it('does month and day arithmetic on date strings', () => {
    expect(startOfMonth('2026-11-28')).toBe('2026-11-01')
    expect(endOfMonth('2026-02-10')).toBe('2026-02-28')
    expect(endOfMonth('2028-02-10')).toBe('2028-02-29')
    expect(addMonths('2026-01-31', -1)).toBe('2025-12-01')
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(daysBetween('2026-11-01', '2026-11-28')).toBe(27)
  })
  it('validates and formats business dates', () => {
    expect(isDateString('2026-02-30')).toBe(false)
    expect(isDateString('2026-11-28')).toBe(true)
    expect(formatBizDate('2026-07-01')).toBe('1 Jul 2026')
  })
  it('builds fiscal presets from the company year', () => {
    const p = rangePresets('2026-11-28', {
      fiscal_year_start: '2026-07-01',
      fiscal_year_end: '2027-06-30',
      fiscal_year_label: '2026-27',
    })
    expect(p.find((x) => x.id === 'fy_to_date')).toMatchObject({
      from: '2026-07-01',
      to: '2026-11-28',
    })
    expect(p.find((x) => x.id === 'last_fy')).toMatchObject({
      from: '2025-07-01',
      to: '2026-06-30',
      label: 'FY 2025-26',
    })
    expect(p.find((x) => x.id === 'last_month')).toMatchObject({
      from: '2026-10-01',
      to: '2026-10-31',
    })
    expect(p.find((x) => x.id === 'this_quarter')).toMatchObject({
      from: '2026-10-01',
    })
  })
})

describe('csv', () => {
  it('writes exact major units', () => {
    expect(minorToCsv(12345678)).toBe('123456.78')
    expect(minorToCsv(-5)).toBe('-0.05')
    expect(minorToCsv(0)).toBe('0.00')
  })
  it('escapes and guards formulas', () => {
    expect(toCsv([['a,b', 'say "hi"', '=SUM(A1)', '-12.50', 3]])).toBe('"a,b","say ""hi""",\'=SUM(A1),-12.50,3')
    expect(toCsv([['হাতে নগদ', null]])).toBe('হাতে নগদ,')
  })
})

const acc = (code: string, type: AccountView['type'], balance: number, parent: string | null = null): AccountView =>
  ({
    id: code,
    code,
    name: code,
    name_bn: '',
    type,
    subtype: '',
    parent_id: parent,
    balance_minor: balance,
  }) as AccountView

describe('account tree', () => {
  const tree = buildAccountTree([
    acc('1131', 'asset', 500, '1130'),
    acc('1130', 'asset', 0),
    acc('1132', 'asset', 300, '1130'),
    acc('1101', 'asset', -100),
    acc('2110', 'liability', 900),
    acc('4100', 'income', 50, 'missing'),
  ])
  it('nests children, rolls up totals and sorts by code', () => {
    const assets = tree.find((g) => g.type === 'asset')!
    expect(assets.nodes.map((n) => n.account.code)).toEqual(['1101', '1130'])
    expect(assets.nodes[1]!.total).toBe(800)
    expect(assets.total).toBe(700)
    expect(assets.count).toBe(4)
  })
  it('keeps orphans as roots and flattens with collapse', () => {
    expect(tree.find((g) => g.type === 'income')!.nodes[0]!.account.code).toBe('4100')
    const assets = tree.find((g) => g.type === 'asset')!.nodes
    expect(flattenTree(assets, new Set()).map((n) => n.account.code)).toEqual(['1101', '1130', '1131', '1132'])
    expect(flattenTree(assets, new Set(['1130'])).map((n) => n.account.code)).toEqual(['1101', '1130'])
    expect(parentIds(tree)).toEqual(['1130'])
  })
  it('survives a parent cycle', () => {
    const t = buildAccountTree([acc('A', 'asset', 1, 'B'), acc('B', 'asset', 2, 'A')])
    expect(t[0]!.total).toBe(3)
  })
})

describe('amounts', () => {
  it('parses typed amounts into paisa', () => {
    expect(amountToMinor('1,450')).toBe(145000)
    expect(amountToMinor('12.5')).toBe(1250)
    expect(amountToMinor('১৪৫০')).toBe(145000)
    expect(amountToMinor('-5')).toBeNull()
    expect(amountToMinor('1.234')).toBeNull()
    expect(amountToMinor('abc')).toBeNull()
    expect(signedAmountToMinor('-1,200.50')).toBe(-120050)
    expect(minorToInput(145050)).toBe('1450.50')
  })
  it('checks the entry balance line by line', () => {
    const l = (account_id: string, debit: string, credit: string): DraftLine => ({
      key: account_id + debit,
      account_id,
      debit,
      credit,
      description: '',
      partner_name: '',
    })
    const b = balanceOf([l('a', '100', ''), l('b', '', '60'), l('c', '', '40'), l('', '', '')])
    expect(b).toMatchObject({
      debit: 10000,
      credit: 10000,
      diff: 0,
      balanced: true,
      usable: 3,
    })
    expect(b.issues.size).toBe(0)
    const bad = balanceOf([l('a', '100', '5'), l('', '10', ''), l('b', '', ''), l('c', 'x', '')])
    expect(bad.balanced).toBe(false)
    expect([...bad.issues.values()]).toEqual(['both', 'account', 'amount', 'invalid'])
  })
})

describe('labels', () => {
  it('formats rates, notes and creators', () => {
    expect(formatRate(1500)).toBe('15%')
    expect(formatRate(750)).toBe('7.5%')
    expect(mushakNote('9.1-note-4')).toBe('Note 4')
    expect(createdByLabel('system:consumer:books__invoice_on_dispatch')).toBe('Automatic (invoice on dispatch)')
    expect(createdByLabel('user:01a21b99-f678 (Nusrat Jahan)')).toBe('Nusrat Jahan')
    expect(createdByLabel('system:books.seed')).toBe('Sample data')
    expect(fieldLabel('lines.0.debit_minor')).toBe('Line 1 debit')
  })
  it('matches wildcard permissions', () => {
    expect(hasPermission(['*'], 'books.period.lock')).toBe(true)
    expect(hasPermission(['books.*'], 'books.period.lock')).toBe(true)
    expect(hasPermission(['books.read'], 'books.journal.post')).toBe(false)
    expect(hasPermission(undefined, 'books.read')).toBe(false)
  })
})

describe('invoice line preview', () => {
  it('prices exclusive and inclusive VAT like the server (half away from zero)', () => {
    // 50 × ৳1,600 at 15% exclusive → net 80,000, VAT 12,000
    expect(lineFigures(parseQty('50')!, 160000, 0, 1500, false)).toEqual({
      net: 8000000,
      tax: 1200000,
      total: 9200000,
    })
    // ৳1,150 VAT-inclusive at 15% → net 1,000 + VAT 150, adding up exactly
    expect(lineFigures(parseQty('1')!, 115000, 0, 1500, true)).toEqual({
      net: 100000,
      tax: 15000,
      total: 115000,
    })
    // 0.5 × ৳0.01 rounds half away from zero to 1 paisa
    expect(lineFigures(parseQty('0.5')!, 1, 0, 0, false).total).toBe(1)
    expect(lineFigures(parseQty('2')!, 50000, 10000, 500, false)).toEqual({
      net: 90000,
      tax: 4500,
      total: 94500,
    })
  })
  it('reads quantities with up to four decimals', () => {
    expect(parseQty('1.2500')).toBe(12500n)
    expect(parseQty('1,000')).toBe(10000000n)
    expect(parseQty('1.23456')).toBeNull()
    expect(parseQty('-1')).toBeNull()
    expect(divRound(-5n, 2n)).toBe(-3n)
  })
})

describe('statement import', () => {
  it('parses quoted CSV with debit and credit columns, day-first dates', () => {
    const csv = '﻿Date,Description,Reference,Debit,Credit\r\n26/11/2026,"Interest, credited",INT/CR,,312.40\r\n27-11-2026,Charges,CHG,"1,250.00",\r\n'
    const p = parseStatementCsv(csv)
    expect(p.errors).toEqual([])
    expect(p.lines).toEqual([
      {
        date: '2026-11-26',
        amount_minor: 31240,
        ref: 'INT/CR',
        description: 'Interest, credited',
        external_id: 'INT/CR',
      },
      {
        date: '2026-11-27',
        amount_minor: -125000,
        ref: 'CHG',
        description: 'Charges',
        external_id: 'CHG',
      },
    ])
  })
  it('reports bad rows and missing columns instead of dropping them', () => {
    const p = parseStatementCsv('Date,Amount\n2026-11-31,10\n2026-11-02,abc\n2026-11-03,0\n03 Nov 2026,(25.50)')
    expect(p.errors.map((e) => e.row)).toEqual([2, 3, 4])
    expect(p.lines).toEqual([{ date: '2026-11-03', amount_minor: -2550 }])
    expect(parseStatementCsv('When,What\n1,2').errors).toHaveLength(2)
    expect(normaliseDate('5.11.26')).toBe('2026-11-05')
  })
  it('reads JSON lines with comments', () => {
    const p = parseJsonl('# export\n{"date":"2026-11-01","amount_minor":-500}\nnot json\n{"date":"2026-11-02"}')
    expect(p.lines).toHaveLength(1)
    expect(p.errors.map((e) => e.row)).toEqual([3, 4])
  })
})
