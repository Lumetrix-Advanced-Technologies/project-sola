import type { IDataObject, IExecuteFunctions, IHttpRequestMethods, INodeExecutionData, INodeType, INodeTypeDescription } from 'n8n-workflow'
import { idempotencyKey, operations } from './shared.ts'

/** Owletly: create and find orders, search products, adjust stock, through Owletly's public API. */
export class Owletly implements INodeType {
  description: INodeTypeDescription = {
    displayName: 'Owletly',
    name: 'owletly',
    icon: 'file:owletly.svg',
    group: ['transform'],
    version: 1,
    subtitle: '={{$parameter["operation"] + ": " + $parameter["resource"]}}',
    description: 'Orders, products and stock in Owletly',
    defaults: { name: 'Owletly' },
    inputs: ['main'],
    outputs: ['main'],
    credentials: [{ name: 'owletlyApi', required: true }],
    properties: [
      {
        displayName: 'Resource',
        name: 'resource',
        type: 'options',
        noDataExpression: true,
        options: [
          { name: 'Order', value: 'order' },
          { name: 'Product', value: 'product' },
          { name: 'Stock', value: 'stock' },
        ],
        default: 'order',
      },
      {
        displayName: 'Operation',
        name: 'operation',
        type: 'options',
        noDataExpression: true,
        displayOptions: { show: { resource: ['order'] } },
        options: [
          { name: 'Create', value: 'create', action: 'Create an order' },
          { name: 'Get', value: 'get', action: 'Get an order by number' },
          { name: 'Get Many', value: 'getMany', action: 'Get many orders' },
        ],
        default: 'create',
      },
      {
        displayName: 'Operation',
        name: 'operation',
        type: 'options',
        noDataExpression: true,
        displayOptions: { show: { resource: ['product'] } },
        options: [{ name: 'Search', value: 'search', action: 'Search products' }],
        default: 'search',
      },
      {
        displayName: 'Operation',
        name: 'operation',
        type: 'options',
        noDataExpression: true,
        displayOptions: { show: { resource: ['stock'] } },
        options: [{ name: 'Adjust', value: 'adjust', action: 'Adjust stock' }],
        default: 'adjust',
      },
      { displayName: 'Customer Name', name: 'customerName', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'Customer Phone', name: 'customerPhone', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'Address', name: 'addressLine1', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'District', name: 'district', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'SKU', name: 'sku', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'Quantity', name: 'qty', type: 'number', default: 1, displayOptions: { show: { resource: ['order'], operation: ['create'] } } },
      { displayName: 'Unique Reference', name: 'reference', type: 'string', default: '', description: 'A value unique per order so a re-run never creates it twice', displayOptions: { show: { resource: ['order', 'stock'], operation: ['create', 'adjust'] } } },
      { displayName: 'Order Number', name: 'number', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['order'], operation: ['get'] } } },
      { displayName: 'Limit', name: 'limit', type: 'number', typeOptions: { minValue: 1, maxValue: 200 }, default: 50, description: 'Max number of results to return', displayOptions: { show: { operation: ['getMany', 'search'] } } },
      { displayName: 'Query', name: 'query', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['product'], operation: ['search'] } } },
      { displayName: 'Product ID', name: 'productId', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['stock'] } } },
      { displayName: 'Warehouse ID', name: 'warehouseId', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['stock'] } } },
      { displayName: 'Change', name: 'qty', type: 'number', default: 0, required: true, description: 'Units to add (positive) or remove (negative)', displayOptions: { show: { resource: ['stock'] } } },
      { displayName: 'Reason', name: 'reason', type: 'string', default: '', required: true, displayOptions: { show: { resource: ['stock'] } } },
    ],
  }

  async execute(this: IExecuteFunctions): Promise<INodeExecutionData[][]> {
    const items = this.getInputData()
    const out: INodeExecutionData[] = []
    const creds = await this.getCredentials('owletlyApi')
    const base = String(creds.apiUrl || 'https://api.owletly.com').replace(/\/+$/, '')
    if (!base.startsWith('https://')) throw new Error('The Owletly API URL must use https')
    for (let i = 0; i < items.length; i++) {
      const resource = this.getNodeParameter('resource', i) as string
      const operation = this.getNodeParameter('operation', i) as string
      const op = operations[`${resource}:${operation}`]
      if (!op) throw new Error(`Unknown operation ${resource}:${operation}`)
      const names = ['customerName', 'customerPhone', 'addressLine1', 'district', 'sku', 'qty', 'reference', 'number', 'limit', 'query',
        'productId', 'warehouseId', 'reason']
      const p: Record<string, unknown> = {}
      for (const n of names) p[n] = this.getNodeParameter(n, i, undefined)
      try {
        const res = (await this.helpers.httpRequestWithAuthentication.call(this, 'owletlyApi', {
          method: op.method as IHttpRequestMethods,
          url: base + op.path(p),
          qs: op.query ? op.query(p) : undefined,
          body: op.body ? op.body(p) : undefined,
          json: true,
          headers: op.idempotent ? { 'Idempotency-Key': idempotencyKey(p.reference) } : undefined,
        })) as IDataObject
        const data = Array.isArray(res.data) ? (res.data as IDataObject[]) : [res]
        for (const d of data) out.push({ json: d, pairedItem: { item: i } })
      } catch (error) {
        if (this.continueOnFail()) {
          out.push({ json: { error: (error as Error).message }, pairedItem: { item: i } })
          continue
        }
        throw error
      }
    }
    return [out]
  }
}
