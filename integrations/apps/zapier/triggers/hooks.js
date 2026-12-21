'use strict'
// Instant triggers on Owletly's outbound webhooks (REST hooks): subscribing registers a webhook endpoint for one event
// type (POST /v1/connect/webhook-endpoints), unsubscribing deletes it, every delivery is checked against the endpoint
// secret, and performList feeds Zapier's sample data and deduplication. kb/architecture/open-platform.md §3 and §6.
const { verifySignature } = require('../lib/owletly')

function hookTrigger({ key, noun, label, description, eventType, listUrl, sample }) {
  return {
    key,
    noun,
    display: { label, description },
    operation: {
      type: 'hook',
      performSubscribe: async (z, bundle) => {
        const res = await z.request({
          method: 'POST',
          url: '/v1/connect/webhook-endpoints',
          body: { url: bundle.targetUrl, event_types: [eventType], description: 'Zapier: ' + label },
        })
        return res.data // {endpoint, secret}: kept by Zapier as subscribeData
      },
      performUnsubscribe: async (z, bundle) => {
        const id = bundle.subscribeData && bundle.subscribeData.endpoint && bundle.subscribeData.endpoint.id
        if (!id) return {}
        await z.request({ method: 'DELETE', url: '/v1/connect/webhook-endpoints/' + encodeURIComponent(id) })
        return {}
      },
      perform: async (z, bundle) => {
        const raw = (bundle.rawRequest && bundle.rawRequest.content) || JSON.stringify(bundle.cleanedRequest)
        const headers = (bundle.rawRequest && bundle.rawRequest.headers) || {}
        const sig = headers['Http-X-Owletly-Signature'] || headers['X-Owletly-Signature'] || headers['x-owletly-signature']
        const secret = bundle.subscribeData && bundle.subscribeData.secret
        if (!verifySignature(secret, sig, raw, Math.floor(Date.now() / 1000))) {
          z.console.log('Owletly webhook dropped: signature check failed')
          return []
        }
        const env = bundle.cleanedRequest
        return [{ id: env.id, type: env.type, created_at: env.created_at, ...env.data }]
      },
      performList: async (z) => {
        const res = await z.request({ url: listUrl, params: { limit: 3 } })
        return (res.data.data || []).map((x) => ({ id: x.id, ...x }))
      },
      sample,
    },
  }
}

const newOrder = hookTrigger({
  key: 'new_order',
  noun: 'Order',
  label: 'New Order',
  description: 'Triggers when an order is created in Owletly (any sales channel).',
  eventType: 'sales.order.created',
  listUrl: '/v1/sales/orders',
  sample: { id: 'evt_sample', type: 'sales.order.created', order_id: '01a2-sample', number: 'SO-2026-000001', total_minor: 57000, currency: 'BDT' },
})

const orderDispatched = hookTrigger({
  key: 'order_dispatched',
  noun: 'Order',
  label: 'Order Dispatched',
  description: 'Triggers when an order is handed to the courier.',
  eventType: 'sales.order.dispatched',
  listUrl: '/v1/sales/orders',
  sample: { id: 'evt_sample2', type: 'sales.order.dispatched', order_id: '01a2-sample', number: 'SO-2026-000001', courier: 'steadfast' },
})

const lowStock = hookTrigger({
  key: 'low_stock',
  noun: 'Product',
  label: 'Stock Running Low',
  description: 'Triggers when a product reaches its reorder point.',
  eventType: 'stock.reorder.triggered',
  listUrl: '/v1/stock/products',
  sample: { id: 'evt_sample3', type: 'stock.reorder.triggered', product_id: '01a2-sample', sku: 'PANJ-M', available: '2' },
})

module.exports = { hookTrigger, newOrder, orderDispatched, lowStock }
