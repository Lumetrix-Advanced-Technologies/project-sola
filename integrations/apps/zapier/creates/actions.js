'use strict'
// Actions: create an order (taken by phone or in person; idempotent), adjust stock (a reason is required, as in the
// console). Both go through Owletly's own REST API, so its rules, roles and audit apply.
const { idempotencyKey } = require('../lib/owletly')

const createOrder = {
  key: 'create_order',
  noun: 'Order',
  display: { label: 'Create Order', description: 'Creates an order in Owletly at the current catalogue prices and reserves the stock.' },
  operation: {
    inputFields: [
      { key: 'customer_name', label: 'Customer name', required: true },
      { key: 'customer_phone', label: 'Customer mobile number', required: true, helpText: 'e.g. 01712345678 or +8801712345678' },
      { key: 'address_line1', label: 'Address', required: true },
      { key: 'district', label: 'District', required: true },
      { key: 'sku', label: 'Product SKU', required: true },
      { key: 'qty', label: 'Quantity', required: true, default: '1' },
      { key: 'payment_method', label: 'Payment method', choices: ['cod', 'prepaid', 'bkash', 'card', 'bank'], default: 'cod' },
      { key: 'idempotency_key', label: 'Unique reference (optional)', helpText: 'Map a value that is unique per order so a retried Zap never creates it twice.' },
    ],
    perform: async (z, bundle) => {
      const d = bundle.inputData
      const res = await z.request({
        method: 'POST',
        url: '/v1/sales/orders',
        headers: { 'Idempotency-Key': idempotencyKey(bundle) },
        body: {
          channel: 'manual',
          customer: { name: d.customer_name, phone: d.customer_phone },
          shipping_address: { line1: d.address_line1, district: d.district },
          lines: [{ sku: d.sku, qty: String(d.qty || '1') }],
          payment_method: d.payment_method || 'cod',
          submit: true,
        },
      })
      return res.data
    },
    sample: { id: '01a2-sample', number: 'SO-2026-000002', status: 'pending_verification', total_minor: 57000, currency: 'BDT' },
  },
}

const adjustStock = {
  key: 'adjust_stock',
  noun: 'Stock adjustment',
  display: { label: 'Adjust Stock', description: 'Adds or removes stock of a product in the default warehouse, with a reason.' },
  operation: {
    inputFields: [
      { key: 'product_id', label: 'Product ID', required: true },
      { key: 'warehouse_id', label: 'Warehouse ID', required: true },
      { key: 'qty', label: 'Change (e.g. -2 or 5)', required: true },
      { key: 'reason', label: 'Reason', required: true },
    ],
    perform: async (z, bundle) => {
      const d = bundle.inputData
      const res = await z.request({
        method: 'POST',
        url: '/v1/stock/moves',
        headers: { 'Idempotency-Key': idempotencyKey(bundle) },
        body: { kind: 'adjustment', ref: 'zapier', note: d.reason, lines: [{ product_id: d.product_id, warehouse_id: d.warehouse_id, qty: String(d.qty) }] },
      })
      return res.data
    },
    sample: { id: '01a2-move', state: 'done', kind: 'adjustment' },
  },
}

module.exports = { createOrder, adjustStock }
