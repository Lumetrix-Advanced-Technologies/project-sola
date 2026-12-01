import { describe, expect, it } from 'vitest'
import { bytes, duration, extensionFits, hoursLabel, statusReason, urlProblem } from './labels'

describe('asset address checks (mirror of the server rules)', () => {
  it('accepts public https addresses', () => {
    expect(urlProblem('https://cdn.example.com/a.glb')).toBeNull()
    expect(urlProblem('https://cdn.example.com:443/a.glb')).toBeNull()
  })
  it('rejects what the server rejects', () => {
    expect(urlProblem('')).toMatch(/Paste/)
    expect(urlProblem('cdn.example.com/a.glb')).toMatch(/not a web address/)
    expect(urlProblem('http://cdn.example.com/a.glb')).toMatch(/https/)
    expect(urlProblem('https://user:pw@cdn.example.com/a.glb')).toMatch(/user name/)
    expect(urlProblem('https://cdn.example.com:8443/a.glb')).toMatch(/port/)
    expect(urlProblem('https://10.0.0.4/a.glb')).toMatch(/public/)
    expect(urlProblem('https://localhost/a.glb')).toMatch(/public/)
    expect(urlProblem('https://files.internal/a.glb')).toMatch(/public/)
    expect(urlProblem('https://cdn/a.glb')).toMatch(/public/)
  })
  it('checks the extension against the kind, and lets extension-less URLs through', () => {
    expect(extensionFits('glb', 'https://x.example.com/m.glb')).toBe(true)
    expect(extensionFits('glb', 'https://x.example.com/m.usdz')).toBe(false)
    expect(extensionFits('usdz', 'https://x.example.com/m.USDZ')).toBe(true)
    expect(extensionFits('image360', 'https://x.example.com/pano.avif?v=2')).toBe(true)
    expect(extensionFits('face_overlay', 'https://x.example.com/glasses.png')).toBe(true)
    expect(extensionFits('glb', 'https://x.example.com/models/123')).toBe(true)
  })
})

describe('words', () => {
  it('explains check failures', () => {
    expect(statusReason('http_404: the server answered 404 Not Found')).toMatch(/HTTP 404 \(not found\)/)
    expect(statusReason('dns_error: x')).toMatch(/host name/)
    expect(statusReason('weird_code: detail')).toBe('weird_code: detail')
    expect(statusReason('')).toBe('')
  })
  it('formats durations, sizes and lifetimes', () => {
    expect(duration(85_224)).toBe('1 min 25 s')
    expect(duration(4_000)).toBe('4 s')
    expect(duration(0)).toBe('0 s')
    expect(duration(3_900_000)).toBe('1 h 5 min')
    expect(bytes(37_118)).toBe('36 KB')
    expect(bytes(5 * 1024 * 1024)).toBe('5 MB')
    expect(bytes(null)).toBe('—')
    expect(hoursLabel(168)).toBe('7 days')
    expect(hoursLabel(24)).toBe('1 day')
    expect(hoursLabel(36)).toBe('36 hours')
  })
})
