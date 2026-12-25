import { describe, expect, it } from 'vitest'
import type { Change, JSONSchema } from '@owletly/ui'
import { patchFromChanges } from '../pages/module/SettingsTab'
import { count, goDuration, humanPath, seconds, shortId } from './format'
import { kbHref, kbImagePath, kbLabel, markdownImageSources, resolveKbPath } from './kbPaths'
import { markSecrets, settingCount } from './schema'
import { incidentSourceLabel } from './status'

describe('kb paths', () => {
  it('resolves relative links against the document directory', () => {
    expect(resolveKbPath('runbooks', '../adr/0014-x.md')).toBe('adr/0014-x.md')
    expect(resolveKbPath('architecture/modules', './ops.md')).toBe('architecture/modules/ops.md')
    expect(resolveKbPath('', 'adr/0001.md')).toBe('adr/0001.md')
  })

  it('refuses links that escape kb/', () => {
    expect(resolveKbPath('brand', '../../brand/tokens.json')).toBeNull()
    expect(kbHref('brand/brand-guidelines.md', '../../brand/tokens.json')).toBeNull()
  })

  it('routes KB markdown into the app and keeps anchors and external links', () => {
    expect(kbHref('runbooks/kill-switch.md', '../adr/0014-manifest.md#context')).toBe('/kb/adr/0014-manifest.md#context')
    expect(kbHref('README.md', '#conventions')).toBe('#conventions')
    expect(kbHref('README.md', 'https://example.com/x')).toBe('https://example.com/x')
    // Source files are not in the KB index: render as plain text.
    expect(kbHref('architecture/modules/ops.md', 'runbooks/x.go')).toBeNull()
  })

  it('finds image sources and resolves only KB images', () => {
    const md = '![family](../../brand/source/a.png)\n![shot](prd-v1-assets/image1.png "Shot")\n<img src="x/y.svg" alt="">'
    expect(markdownImageSources(md)).toEqual(['../../brand/source/a.png', 'prd-v1-assets/image1.png', 'x/y.svg'])
    expect(kbImagePath('product/prd-v1-original.md', 'prd-v1-assets/image1.png')).toBe('product/prd-v1-assets/image1.png')
    expect(kbImagePath('brand/brand-guidelines.md', '../../brand/source/a.png')).toBeNull()
    expect(kbImagePath('README.md', 'https://cdn.example/x.png')).toBeNull()
  })

  it('labels tree entries briefly', () => {
    expect(kbLabel('adr/0014-x.md', 'ADR-0014: Manifest-driven `ops` control plane')).toBe('0014 Manifest-driven ops control plane')
    expect(kbLabel('runbooks/jobs.md', 'Runbook — Background jobs')).toBe('Background jobs')
    expect(kbLabel('architecture/modules/shield.md', 'shield — Owletly shield module')).toBe('shield')
    expect(kbLabel('adr/0000-template.md', 'MADR 4.0 front matter. Copy this file to kb/adr/…')).toBe('0000 template')
  })
})

describe('patchFromChanges', () => {
  it('writes only changed leaves, nested at their path', () => {
    const changes: Change[] = [
      { path: '/risk_threshold', before: 70, after: 85, kind: 'changed' },
      { path: '/credentials/steadfast/api_key', before: '••••••••', after: 'sk_test_1', kind: 'changed' },
      { path: '/blocked_districts', before: [], after: ['Bhola'], kind: 'changed' },
    ]
    expect(patchFromChanges(changes)).toEqual({ risk_threshold: 85, credentials: { steadfast: { api_key: 'sk_test_1' } }, blocked_districts: ['Bhola'] })
  })

  it('sends null for a cleared value so the inherited value applies again', () => {
    expect(patchFromChanges([{ path: '/alert_email', before: 'a@b.c', after: undefined, kind: 'removed' }])).toEqual({ alert_email: null })
  })
})

describe('markSecrets', () => {
  it('marks every server-side secret as x-secret, nested and in maps', () => {
    const schema: JSONSchema = {
      type: 'object',
      properties: {
        name: { type: 'string' },
        credentials: {
          type: 'object',
          properties: { bkash: { type: 'object', properties: { app_key: { type: 'string', writeOnly: true, format: 'password' } } } },
        },
        tokens: { type: 'object', additionalProperties: { type: 'string', 'x-sensitive': true } },
      },
    }
    const out = markSecrets(schema)
    expect(out.properties?.name?.['x-secret']).toBeUndefined()
    expect(out.properties?.credentials?.properties?.bkash?.properties?.app_key?.['x-secret']).toBe(true)
    expect((out.properties?.tokens?.additionalProperties as JSONSchema)['x-secret']).toBe(true)
    // The input is not mutated.
    expect(schema.properties?.credentials?.properties?.bkash?.properties?.app_key?.['x-secret']).toBeUndefined()
    expect(settingCount(out)).toBe(3)
  })
})

describe('format', () => {
  it('formats counts with lakh grouping and durations', () => {
    expect(count(1234567)).toBe('12,34,567')
    expect(seconds(42)).toBe('42 s')
    expect(seconds(3720)).toBe('1 h 2 min')
    expect(goDuration(86_400_000_000_000)).toBe('1 d')
    expect(goDuration(60_000_000_000)).toBe('1 min')
    expect(humanPath('credentials.steadfast.api_key')).toBe('credentials › steadfast › api key')
    expect(shortId('01a21b99-f650-7e9f-bb2e-963f84cd79f2')).toBe('01a21b99…79f2')
  })
})

describe('incident source', () => {
  it('names a module that opened the incident through the Incidents port, never an operator', () => {
    expect(incidentSourceLabel('module', 'pilot')).toBe('Opened automatically by module pilot')
    expect(incidentSourceLabel('module')).toBe('Opened automatically by a module')
    expect(incidentSourceLabel('manual', 'pilot')).toBe('Opened by an operator')
    expect(incidentSourceLabel('kill_switch', 'pilot')).toBe('Kill switch')
    expect(incidentSourceLabel('seed')).toBe('Demo seed')
    expect(incidentSourceLabel('something_new')).toBe('something_new')
  })
})
