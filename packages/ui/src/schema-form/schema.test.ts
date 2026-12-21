import { describe, expect, it } from 'vitest'
import {
  applyDefaults,
  diffValues,
  displayValue,
  getAt,
  humanize,
  joinPointer,
  labelForPointer,
  prune,
  resolveType,
  setAt,
  splitPointer,
  validate,
  type JSONSchema,
} from './schema'
import { attachErrors, fieldErrorsToPointers, renderedPointers } from './useSchemaForm'

const courierSchema: JSONSchema = {
  type: 'object',
  required: ['mode', 'support_email'],
  properties: {
    mode: { type: 'string', enum: ['simulator', 'live'], default: 'simulator' },
    support_email: { type: 'string', format: 'email' },
    webhook_url: { type: 'string', format: 'uri' },
    max_retries: { type: 'integer', minimum: 0, maximum: 10, default: 3 },
    fee_ratio: { type: 'number', exclusiveMinimum: 0, maximum: 1 },
    enabled: { type: 'boolean', default: true },
    go_live: { type: 'string', format: 'date' },
    districts: { type: 'array', items: { type: 'string', minLength: 2 }, uniqueItems: true, maxItems: 3 },
    thresholds: {
      type: 'object',
      title: 'Risk thresholds',
      properties: {
        block_above: { type: 'integer', minimum: 0, maximum: 100, default: 80 },
        voice_above: { type: 'integer', minimum: 0, maximum: 100 },
      },
      additionalProperties: false,
    },
  },
}

describe('JSON pointers', () => {
  it('escape ~ and / per RFC 6901', () => {
    expect(joinPointer('', 'a/b')).toBe('/a~1b')
    expect(joinPointer('/x', 'm~n')).toBe('/x/m~0n')
    expect(splitPointer('/a~1b/m~0n')).toEqual(['a/b', 'm~n'])
    expect(splitPointer('')).toEqual([])
  })
  it('getAt / setAt are immutable and create intermediates', () => {
    const v = { a: { b: 1 }, list: [1, 2] }
    const next = setAt(v, '/a/c/d', 5)
    expect(next).toEqual({ a: { b: 1, c: { d: 5 } }, list: [1, 2] })
    expect(v).toEqual({ a: { b: 1 }, list: [1, 2] })
    expect(getAt(next, '/a/c/d')).toBe(5)
    expect(getAt(next, '/list/1')).toBe(2)
    expect(getAt(next, '/missing/deep')).toBeUndefined()
    expect(setAt(v, '/a/b', undefined)).toEqual({ a: {}, list: [1, 2] })
    expect(setAt(v, '/list/0', 9).list).toEqual([9, 2])
  })
})

describe('resolveType', () => {
  it('handles unions, enums and shape-only schemas', () => {
    expect(resolveType({ type: ['string', 'null'] })).toEqual({ type: 'string', nullable: true })
    expect(resolveType({ enum: ['a', 'b'] })).toEqual({ type: 'string', nullable: false })
    expect(resolveType({ enum: [1, 2, null] })).toEqual({ type: 'integer', nullable: true })
    expect(resolveType({ properties: {} }).type).toBe('object')
    expect(resolveType({ items: { type: 'string' } }).type).toBe('array')
    expect(resolveType({}).type).toBe('unknown')
  })
})

describe('applyDefaults', () => {
  it('fills missing values deeply without overwriting', () => {
    expect(applyDefaults(courierSchema, { max_retries: 7 })).toEqual({
      mode: 'simulator',
      max_retries: 7,
      enabled: true,
      thresholds: { block_above: 80 },
    })
  })
  it('does not share default references between forms', () => {
    const s: JSONSchema = { type: 'object', properties: { tags: { type: 'array', default: ['a'] } } }
    const a = applyDefaults(s, {}) as { tags: string[] }
    a.tags.push('mutated')
    expect(applyDefaults(s, {})).toEqual({ tags: ['a'] })
  })
  it('keeps explicit false/0/empty values', () => {
    expect(applyDefaults(courierSchema, { enabled: false, max_retries: 0 })).toMatchObject({ enabled: false, max_retries: 0 })
  })
})

describe('validate', () => {
  const ok = { mode: 'live', support_email: 'ops@dhakathreads.test' }

  it('accepts a valid value', () => {
    expect(validate(courierSchema, applyDefaults(courierSchema, ok))).toEqual({})
  })

  it('flags required fields (missing, empty string or null)', () => {
    expect(validate(courierSchema, {})).toEqual({ '/mode': 'Required', '/support_email': 'Required' })
    expect(validate(courierSchema, { mode: 'live', support_email: '' })).toEqual({ '/support_email': 'Required' })
  })

  it('checks enum, formats and ranges with plain-language messages', () => {
    const e = validate(courierSchema, {
      ...ok,
      mode: 'turbo',
      support_email: 'nope',
      webhook_url: 'example.com/hook',
      max_retries: 11,
      fee_ratio: 0,
      go_live: '2026-02-30',
    })
    expect(e['/mode']).toBe('Choose one of: Simulator, Live')
    expect(e['/support_email']).toBe('Enter a valid email address')
    expect(e['/webhook_url']).toBe('Enter a full URL, including https://')
    expect(e['/max_retries']).toBe('Must be at most 10')
    expect(e['/fee_ratio']).toBe('Must be greater than 0')
    expect(e['/go_live']).toBe('Enter a valid date (YYYY-MM-DD)')
  })

  it('requires whole numbers for integers and numbers for number fields', () => {
    expect(validate(courierSchema, { ...ok, max_retries: 2.5 })['/max_retries']).toBe('Must be a whole number')
    // A half-typed number is kept as text by the form so validation can say so.
    expect(validate(courierSchema, { ...ok, max_retries: '3x' })['/max_retries']).toBe('Enter a number')
  })

  it('validates arrays: items, uniqueness, size — surfaced on the list field', () => {
    expect(validate(courierSchema, { ...ok, districts: ['Dhaka', 'Dhaka'] })['/districts']).toBe('Remove the duplicate “Dhaka”')
    expect(validate(courierSchema, { ...ok, districts: ['a', 'b', 'c', 'd'] })['/districts']).toBe('Use at most 3 items')
    const e = validate(courierSchema, { ...ok, districts: ['Dhaka', 'X'] })
    expect(e['/districts/1']).toBe('Use at least 2 characters')
    expect(e['/districts']).toBe('Item “X” — use at least 2 characters')
  })

  it('validates nested objects and rejects unknown keys when closed', () => {
    const e = validate(courierSchema, { ...ok, thresholds: { block_above: 120, rogue: 1 } })
    expect(e['/thresholds/block_above']).toBe('Must be at most 100')
    expect(e['/thresholds']).toBe('Unknown field: rogue')
  })

  it('allows null for nullable fields only', () => {
    const s: JSONSchema = { type: 'object', required: ['a', 'b'], properties: { a: { type: ['string', 'null'] }, b: { type: 'string' } } }
    expect(validate(s, { a: null, b: null })).toEqual({ '/b': 'Required' })
  })

  it('supports pattern with unicode and ignores invalid patterns', () => {
    const s: JSONSchema = { type: 'string', pattern: '^\\+8801[3-9]\\d{8}$' }
    expect(validate(s, '+8801712345678')).toEqual({})
    expect(validate(s, '01712345678')).toEqual({ '': "Doesn't match the expected format" })
    expect(validate({ type: 'string', pattern: '(' }, 'x')).toEqual({})
  })
})

describe('diffValues', () => {
  it('reports leaf changes with kinds and treats empty string as unset', () => {
    const before = { mode: 'simulator', max_retries: 3, thresholds: { block_above: 80 }, districts: ['Dhaka'] }
    const after = { mode: 'live', max_retries: 3, thresholds: { block_above: 70, voice_above: 40 }, districts: ['Dhaka', 'Sylhet'], support_email: '' }
    expect(diffValues(before, after)).toEqual([
      { path: '/mode', before: 'simulator', after: 'live', kind: 'changed' },
      { path: '/thresholds/block_above', before: 80, after: 70, kind: 'changed' },
      { path: '/thresholds/voice_above', before: undefined, after: 40, kind: 'added' },
      { path: '/districts', before: ['Dhaka'], after: ['Dhaka', 'Sylhet'], kind: 'changed' },
    ])
    expect(diffValues({ a: 1 }, {})).toEqual([{ path: '/a', before: 1, after: undefined, kind: 'removed' }])
    expect(diffValues({ a: [1, 2] }, { a: [1, 2] })).toEqual([])
  })
})

describe('labels and display', () => {
  it('humanizes keys with known acronyms', () => {
    expect(humanize('max_retries')).toBe('Max retries')
    expect(humanize('webhookUrl')).toBe('Webhook URL')
    expect(humanize('cod_fee_vat')).toBe('COD fee VAT')
  })
  it('labels pointers from titles', () => {
    expect(labelForPointer(courierSchema, '/thresholds/block_above')).toBe('Risk thresholds › Block above')
    expect(labelForPointer(courierSchema, '/districts/0')).toBe('Districts › #1')
  })
  it('displays values for diffs, masking secrets', () => {
    expect(displayValue(true)).toBe('On')
    expect(displayValue(undefined)).toBe('Not set')
    expect(displayValue('simulator', courierSchema.properties?.mode)).toBe('Simulator')
    expect(displayValue('sk_live_123', { type: 'string', 'x-secret': true })).toBe('••••••')
    expect(displayValue(['a', 'b'])).toBe('a, b')
    expect(displayValue(1234.5)).toBe('1,234.5')
  })
  it('prunes empty strings and undefined but keeps false/0/arrays', () => {
    expect(prune({ a: '', b: undefined, c: 0, d: false, e: [], f: { g: '' } })).toEqual({ c: 0, d: false, e: [], f: {} })
  })
})

describe('server error mapping', () => {
  it('maps owletly-core dotted field paths and "$" to pointers', () => {
    expect(
      fieldErrorsToPointers([
        { field: 'thresholds.block_above', message: 'too high' },
        { field: '$', message: 'bad document' },
        { field: '/mode', message: 'nope' },
        { field: 'districts.1', message: 'unknown district' },
      ]),
    ).toEqual({ '/thresholds/block_above': 'too high', '': 'bad document', '/mode': 'nope', '/districts/1': 'unknown district' })
  })
  it('attaches errors to the nearest rendered field', () => {
    const rendered = renderedPointers(courierSchema)
    expect(rendered.has('/thresholds/voice_above')).toBe(true)
    expect(rendered.has('/districts/0')).toBe(false)
    expect(attachErrors({ '/districts/1': 'x', '/ghost/field': 'y' }, rendered)).toEqual({ '/districts': 'x', '': 'y' })
  })
})
