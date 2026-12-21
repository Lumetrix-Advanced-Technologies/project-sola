'use strict'
// API-key authentication: the owner creates a key in Owletly → Developer → Create key, access "Automations (Zapier,
// Make, n8n)" (scopes read, write, webhooks:manage; role Sales by default, Admin to publish listings). The connection
// label names the workspace and the key, never the key itself.
module.exports = {
  type: 'custom',
  fields: [
    {
      key: 'api_key',
      label: 'API key',
      type: 'password',
      required: true,
      helpText:
        'In Owletly open Developer → Create key, choose "Automations (Zapier, Make, n8n)" and paste the key (it starts with owletly_sk_). [How to create a key](https://owletly.com/docs/automations)',
    },
    {
      key: 'api_url',
      label: 'API address',
      type: 'string',
      required: false,
      default: 'https://api.owletly.com',
      helpText: 'Leave as is unless Owletly support gave you another address.',
    },
  ],
  test: { url: '/v1/identity/me', method: 'GET' },
  connectionLabel: '{{json.tenant.name}} ({{json.api_key.name}})',
}
