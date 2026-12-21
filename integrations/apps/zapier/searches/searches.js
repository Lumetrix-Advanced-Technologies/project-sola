'use strict'
// Searches: a product by SKU or name, an order by its number.
const findProduct = {
  key: 'find_product',
  noun: 'Product',
  display: { label: 'Find Product', description: 'Finds a product by SKU or name.' },
  operation: {
    inputFields: [{ key: 'query', label: 'SKU or name', required: true }],
    perform: async (z, bundle) => {
      const res = await z.request({ url: '/v1/stock/search', params: { q: bundle.inputData.query, limit: 5 } })
      return res.data.data || []
    },
    sample: { id: '01a2-product', sku: 'PANJ-M', name: 'Cotton panjabi (M)', list_price_minor: 250000, currency: 'BDT' },
  },
}

const findOrder = {
  key: 'find_order',
  noun: 'Order',
  display: { label: 'Find Order', description: 'Finds an order by its number (e.g. SO-2026-000001).' },
  operation: {
    inputFields: [{ key: 'number', label: 'Order number', required: true }],
    perform: async (z, bundle) => {
      const res = await z.request({ url: '/v1/sales/orders/by-number/' + encodeURIComponent(bundle.inputData.number), skipThrowForStatus: true })
      if (res.status === 404) return []
      return [res.data]
    },
    sample: { id: '01a2-order', number: 'SO-2026-000001', status: 'delivered' },
  },
}

module.exports = { findProduct, findOrder }
