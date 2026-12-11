import type { IAuthenticateGeneric, ICredentialTestRequest, ICredentialType, INodeProperties } from 'n8n-workflow'

/**
 * An Owletly API key (Developer → Create key → "Automations (Zapier, Make, n8n)": scopes read, write,
 * webhooks:manage). Sent as a bearer token; tested on GET /v1/identity/me.
 */
export class OwletlyApi implements ICredentialType {
  name = 'owletlyApi'
  displayName = 'Owletly API'
  documentationUrl = 'https://owletly.com/docs/automations'
  properties: INodeProperties[] = [
    {
      displayName: 'API Key',
      name: 'apiKey',
      type: 'string',
      typeOptions: { password: true },
      default: '',
      required: true,
      description: 'In Owletly open Developer → Create key and choose "Automations". The key starts with owletly_sk_.',
    },
    {
      displayName: 'API URL',
      name: 'apiUrl',
      type: 'string',
      default: 'https://api.owletly.com',
      description: 'Leave as is unless Owletly support gave you another address',
    },
  ]
  authenticate: IAuthenticateGeneric = {
    type: 'generic',
    properties: { headers: { Authorization: '=Bearer {{$credentials.apiKey}}' } },
  }
  test: ICredentialTestRequest = {
    request: { baseURL: '={{$credentials.apiUrl}}', url: '/v1/identity/me' },
  }
}
