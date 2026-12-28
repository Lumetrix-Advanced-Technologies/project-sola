import { describe, expect, it } from 'vitest'
import { gameLinkUrl } from './link'

describe('the game link to copy (hosting-topology.md WEB-8)', () => {
  it('an absolute link as the server sent it; a relative one on the shopper pages’ origin, never the console’s', () => {
    expect(gameLinkUrl('https://pay.owletly.com/play/abc', '')).toBe('https://pay.owletly.com/play/abc')
    expect(gameLinkUrl('http://localhost:5175/play/abc', 'https://pay.example')).toBe('http://localhost:5175/play/abc')
    expect(gameLinkUrl('/play/abc', 'https://pay.example/')).toBe('https://pay.example/play/abc')
    expect(gameLinkUrl('play/abc', 'https://pay.example')).toBe('https://pay.example/play/abc')
    expect(gameLinkUrl('/play/abc', '')).toBeNull()
    expect(gameLinkUrl('', 'https://pay.example')).toBeNull()
  })
})
