import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { fakeApi, me, renderAt } from '../modules/connect/test/harness'
import { Component as Settings } from './SettingsPage'

describe('Workspace settings', () => {
  it('sends API keys to the Developer page; areas still being built stay marked', async () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined)])
    renderAt(<Settings />, { path: '/settings', client, roles: ['owner'] })
    expect(await screen.findByText('Dhaka Threads Ltd.')).toBeInTheDocument()
    const link = screen.getByRole('link', { name: 'Open Developer: API keys' })
    expect(link).toHaveAttribute('href', '/developer')
    expect(link).toHaveTextContent('Open Developer')
    // API keys and Team (public beta, B2) are no longer "coming online"; Companies still is
    expect(screen.getAllByText('Coming online')).toHaveLength(1)
    expect(screen.getByRole('link', { name: 'Open Team: Team' })).toHaveAttribute('href', '/settings/team')
    expect(screen.getByRole('link', { name: 'Open Notifications: Notifications' })).toHaveAttribute('href', '/settings/notifications')
  })
})
