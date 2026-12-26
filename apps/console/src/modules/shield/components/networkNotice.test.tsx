import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { NetworkNotice } from '@owletly/sdk/modules/shield'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { NetworkNoticeCard } from './NetworkNoticeCard'

// D-1686 (beta plan D1): what shoppers are told, whether their orders are shared, and the WooCommerce snippet.

const notice = (over: Partial<NetworkNotice> = {}): NetworkNotice => ({
  shown_version: '2026-12-07',
  recorded_version: '2026-12-07',
  current: true,
  sharing: true,
  share_woocommerce: false,
  heading: { en: 'How your information is used', bn: 'আপনার তথ্য কীভাবে ব্যবহার হয়' },
  text: { en: 'Dhaka Threads uses Owletly to manage its orders.', bn: 'Dhaka Threads অর্ডার পরিচালনার জন্য Owletly ব্যবহার করে।' },
  privacy_url: 'https://owletly.com/legal/privacy',
  woocommerce_snippet: "<?php\nadd_action( 'woocommerce_review_order_before_submit', 'owletly' );",
  ...over,
})

function page(n: NetworkNotice, permissions = ['*']) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions, pack: 'BD' }) } : undefined),
    ({ method, path }) => (method === 'GET' && path === '/v1/shield/network-notice' ? { body: n } : undefined),
    ({ method, path }) => (method === 'PUT' && path === '/v1/shield/settings' ? { body: { settings: {}, credentials: {}, overridden_keys: [] } } : undefined),
  ])
}

describe('the shopper notice card', () => {
  it('says the notice is shown and recorded, and shows its text in both languages', async () => {
    const { client } = page(notice())
    renderAt(<NetworkNoticeCard />, { path: '/shield', client, roles: ['owner'] })
    expect(await screen.findByText(/Notice version 2026-12-07 is shown and recorded: orders your shoppers place/)).toBeInTheDocument()
    expect(screen.getByText('Dhaka Threads uses Owletly to manage its orders.')).toBeInTheDocument()
    expect(screen.getByText('Dhaka Threads অর্ডার পরিচালনার জন্য Owletly ব্যবহার করে।')).toHaveAttribute('lang', 'bn')
  })

  it('says nothing is shared until Owletly records the version', async () => {
    const { client } = page(notice({ recorded_version: '', current: false, sharing: false }))
    renderAt(<NetworkNoticeCard />, { path: '/shield', client, roles: ['owner'] })
    expect(await screen.findByText(/has not recorded it yet: no order is shared/)).toBeInTheDocument()
  })

  it('shows the WooCommerce snippet and switches network_share_woocommerce on', async () => {
    const user = userEvent.setup()
    const { client, calls } = page(notice())
    renderAt(<NetworkNoticeCard />, { path: '/shield', client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: 'Show the snippet' }))
    expect(screen.getByText(/woocommerce_review_order_before_submit/)).toBeInTheDocument()
    const sw = screen.getByRole('switch', { name: 'My WooCommerce shop shows the notice' })
    await waitFor(() => expect(sw).not.toBeDisabled())
    await user.click(sw)
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ network_share_woocommerce: true }))
  })

  it('lets only a settings manager change it', async () => {
    const { client } = page(notice(), ['shield.read'])
    renderAt(<NetworkNoticeCard />, { path: '/shield', client, roles: ['viewer'] })
    expect(await screen.findByRole('switch', { name: 'My WooCommerce shop shows the notice' })).toBeDisabled()
  })
})
