import { describe, expect, it } from 'vitest'
import { appRuntimeConfig, basenameOf } from './runtime'

describe('the console and ops follow their build (hosting-topology.md WEB-7, WEB-8)', () => {
  it('the router basename: none at the root, the path without its trailing slash under one', () => {
    expect(basenameOf('/')).toBeUndefined()
    expect(basenameOf('')).toBeUndefined()
    expect(basenameOf('./')).toBeUndefined()
    expect(basenameOf('/app/')).toBe('/app')
    expect(basenameOf('/shop/app//')).toBe('/shop/app')
    expect(basenameOf('ops/')).toBe('/ops')
  })

  it('the runtime file is read under the base in a production build only, never in the demo', () => {
    const env = { PROD: true, BASE_URL: '/app/', VITE_OWLETLY_API_URL: 'https://api.example.com' }
    expect(appRuntimeConfig(env)).toEqual({
      build: { apiUrl: 'https://api.example.com', consoleUrl: undefined, siteUrl: undefined, checkoutUrl: undefined },
      url: '/app/owletly-config.json',
      pageUrl: '/app/index.html',
    })
    expect(appRuntimeConfig({ ...env, VITE_OWLETLY_DEMO: '1' }).url).toBeUndefined()
    expect(appRuntimeConfig({ ...env, PROD: false }).url).toBeUndefined()
  })
})
