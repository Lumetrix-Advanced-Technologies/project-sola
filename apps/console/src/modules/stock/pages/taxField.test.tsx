import { describe, expect, it } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { RouterProvider, createMemoryRouter } from 'react-router'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, me } from '../../connect/test/harness'
import { Component as ProductEdit } from './ProductEdit'

const OWNER = { roles: ['owner'], permissions: ['*'] }

/** A new product's form in a workspace on `pack` (its leave-page guard needs a data router). */
function renderNewProduct(pack: 'BD' | 'INTL') {
  const api = fakeApi([
    ({ path: p }) => (p === '/v1/identity/me' ? { body: me({ ...OWNER, pack }) } : undefined),
    ({ path: p }) => (p === '/v1/stock/categories' || p === '/v1/stock/price-events' ? { body: { data: [], next_cursor: null } } : undefined),
  ])
  const router = createMemoryRouter([{ path: '/stock/products/new', element: <ProductEdit /> }], { initialEntries: ['/stock/products/new'] })
  render(
    <OwletlyProvider client={api.client} auth={fakeAuth(OWNER.roles)} queryClient={createOwletlyQueryClient()}>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </OwletlyProvider>,
  )
}

// BUG-1067: the product editor said "VAT … for invoices and Mushak 6.3" in every workspace, although an Australian
// workspace's regime is GST and Mushak 6.3 is a Bangladeshi NBR form
describe('Stock: the product form names its tax field by the workspace’s regime', () => {
  it('an Australian workspace asks for GST and never mentions Mushak 6.3', async () => {
    renderNewProduct('INTL')
    await waitFor(() => expect(screen.getByLabelText(/^GST/)).toBeInTheDocument())
    expect(screen.queryByLabelText(/^VAT/)).not.toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/Mushak/)
    expect(screen.getByText('Percent, for tax invoices.')).toBeInTheDocument()
  })

  it('a Bangladesh workspace asks for VAT, for invoices and Mushak 6.3', async () => {
    renderNewProduct('BD')
    await waitFor(() => expect(screen.getByLabelText(/^VAT/)).toBeInTheDocument())
    expect(screen.getByText('Percent, for invoices and Mushak 6.3.')).toBeInTheDocument()
  })
})
