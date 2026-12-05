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
    // API keys are no longer "coming online"; Team and Companies still are
    expect(screen.getAllByText('Coming online')).toHaveLength(2)
  })
})
