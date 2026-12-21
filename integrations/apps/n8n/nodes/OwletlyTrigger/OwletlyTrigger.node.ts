import type { IHookFunctions, INodeType, INodeTypeDescription, IWebhookFunctions, IWebhookResponseData } from 'n8n-workflow'
import { triggerEvents, verifySignature } from '../Owletly/shared.ts'

/**
 * Starts a workflow on an Owletly event: activation registers a webhook endpoint for the chosen events
 * (POST /v1/connect/webhook-endpoints), deactivation deletes it, and every delivery is checked against the endpoint
 * secret (X-Owletly-Signature) before the workflow runs.
 */
export class OwletlyTrigger implements INodeType {
  description: INodeTypeDescription = {
    displayName: 'Owletly Trigger',
    name: 'owletlyTrigger',
    icon: 'file:owletly.svg',
    group: ['trigger'],
    version: 1,
    description: 'Starts the workflow when an Owletly event happens',
    defaults: { name: 'Owletly Trigger' },
    inputs: [],
    outputs: ['main'],
    credentials: [{ name: 'owletlyApi', required: true }],
    webhooks: [{ name: 'default', httpMethod: 'POST', responseMode: 'onReceived', path: 'webhook' }],
    properties: [
      { displayName: 'Events', name: 'events', type: 'multiOptions', options: triggerEvents, default: ['sales.order.created'], required: true },
    ],
  }

  webhookMethods = {
    default: {
      async checkExists(this: IHookFunctions): Promise<boolean> {
        return Boolean(this.getWorkflowStaticData('node').endpointId)
      },
      async create(this: IHookFunctions): Promise<boolean> {
        const creds = await this.getCredentials('owletlyApi')
        const res = (await this.helpers.httpRequestWithAuthentication.call(this, 'owletlyApi', {
          method: 'POST',
          url: String(creds.apiUrl || 'https://api.owletly.com').replace(/\/+$/, '') + '/v1/connect/webhook-endpoints',
          body: { url: this.getNodeWebhookUrl('default'), event_types: this.getNodeParameter('events'), description: 'n8n' },
          json: true,
        })) as { endpoint: { id: string }; secret: string }
        const data = this.getWorkflowStaticData('node')
        data.endpointId = res.endpoint.id
        data.secret = res.secret
        return true
      },
      async delete(this: IHookFunctions): Promise<boolean> {
        const data = this.getWorkflowStaticData('node')
        if (data.endpointId) {
          const creds = await this.getCredentials('owletlyApi')
          await this.helpers.httpRequestWithAuthentication.call(this, 'owletlyApi', {
            method: 'DELETE',
            url: String(creds.apiUrl || 'https://api.owletly.com').replace(/\/+$/, '') + '/v1/connect/webhook-endpoints/' + encodeURIComponent(String(data.endpointId)),
          })
        }
        delete data.endpointId
        delete data.secret
        return true
      },
    },
  }

  async webhook(this: IWebhookFunctions): Promise<IWebhookResponseData> {
    const req = this.getRequestObject() as unknown as { rawBody?: Buffer; body: unknown }
    const raw = req.rawBody ? req.rawBody.toString('utf8') : JSON.stringify(req.body)
    const secret = String(this.getWorkflowStaticData('node').secret || '')
    const sig = this.getHeaderData()['x-owletly-signature'] as string | undefined
    if (!verifySignature(secret, sig, raw, Math.floor(Date.now() / 1000))) {
      return { webhookResponse: 'signature check failed', noWebhookResponse: false }
    }
    return { workflowData: [[{ json: req.body as Record<string, unknown> }]] }
  }
}
