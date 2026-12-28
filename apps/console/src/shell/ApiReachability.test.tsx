import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { checkApiReachable } from '@owletly/sdk'
import { errorTrail } from '../app/errorTrail'
import { ApiReachabilityBanner } from './ApiReachability'

type Check = typeof checkApiReachable

describe('the start-up check of a cross-origin API (hosting-topology.md WEB-10)', () => {
  afterEach(() => errorTrail.clear())

  it('says which API this site cannot reach, records it for feedback, and can be dismissed', async () => {
    const check = vi.fn<Check>(async () => ({ state: 'unreachable', origin: 'https://api.example.com' }))
    render(<ApiReachabilityBanner baseUrl="https://api.example.com" check={check} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('The API at api.example.com is not reachable from this site.')
    expect(screen.getByRole('alert')).toHaveTextContent(/CORS.*Content-Security-Policy/)
    expect(check).toHaveBeenCalledWith('https://api.example.com')
    expect(errorTrail.recent()).toEqual([expect.objectContaining({ kind: 'api', route: '/healthz', code: 'api_unreachable_cross_origin' })])
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows nothing when the API answers, is same-origin, or the browser is offline', async () => {
    for (const answer of [{ state: 'ok' }, { state: 'skipped', reason: 'same-origin' }, { state: 'skipped', reason: 'offline' }] as const) {
      const check = vi.fn<Check>(async () => answer)
      const { unmount } = render(<ApiReachabilityBanner baseUrl="" check={check} />)
      await waitFor(() => expect(check).toHaveBeenCalled())
      expect(screen.queryByRole('alert')).toBeNull()
      unmount()
    }
    expect(errorTrail.recent()).toEqual([])
  })

  it('a page older than its host configuration asks for a reload, records it, and still checks the API (WEB-2)', async () => {
    const check = vi.fn<Check>(async () => ({ state: 'ok' }))
    const reload = vi.fn()
    render(<ApiReachabilityBanner baseUrl="https://api.example.com" stale check={check} reload={reload} />)
    expect(screen.getByRole('alert')).toHaveTextContent('A newer version of this page is available.')
    await userEvent.click(screen.getByRole('button', { name: 'Reload' }))
    expect(reload).toHaveBeenCalledTimes(1)
    expect(errorTrail.recent()).toEqual([expect.objectContaining({ route: '/owletly-config.json', code: 'page_older_than_config' })])
    await waitFor(() => expect(check).toHaveBeenCalled())
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('a host whose configuration and page disagree is named as a set-up problem, without a reload that cannot fix it (WEB-2)', async () => {
    const check = vi.fn<Check>(async () => ({ state: 'ok' }))
    const reload = vi.fn()
    render(<ApiReachabilityBanner baseUrl="https://api.example.com" configMismatch check={check} reload={reload} />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('This site is not set up correctly.')
    expect(alert).toHaveTextContent('it keeps using api.example.com')
    expect(alert).toHaveTextContent('Reloading will not help')
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull()
    expect(screen.queryByText('A newer version of this page is available.')).toBeNull()
    expect(errorTrail.recent()).toEqual([expect.objectContaining({ route: '/owletly-config.json', code: 'page_config_mismatch' })])
    await waitFor(() => expect(check).toHaveBeenCalled())
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(reload).not.toHaveBeenCalled()
  })
})
