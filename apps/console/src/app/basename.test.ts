import { describe, expect, it } from 'vitest'
import { basenameOf } from './basename'

describe('the router basename follows the build base (hosting-topology.md WEB-7)', () => {
  it('none at the root, the path without its trailing slash under one', () => {
    expect(basenameOf('/')).toBeUndefined()
    expect(basenameOf('')).toBeUndefined()
    expect(basenameOf('./')).toBeUndefined()
    expect(basenameOf('/app/')).toBe('/app')
    expect(basenameOf('/shop/app//')).toBe('/shop/app')
    expect(basenameOf('ops/')).toBe('/ops')
    // the test build is served at the root
    expect(basenameOf()).toBeUndefined()
  })
})
