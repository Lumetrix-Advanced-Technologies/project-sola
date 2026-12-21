import { Bot, Code2, Webhook } from 'lucide-react'
import { defineModule } from '../types'

/**
 * developer — the open platform for the owner's own tools (ADR-0025 §5-6, D-746): scoped API keys, signed outbound
 * webhooks and the MCP server at /mcp. Part of the owletly parent family (`productOf('developer')` is `platform`), so
 * its one sidebar entry sits with the workspace items; webhooks and MCP are tabs inside the area and palette entries.
 * Screens use @owletly/sdk developer.ts; docs: kb/architecture/open-platform.md.
 */
export default defineModule({
  id: 'developer',
  order: 2,
  nav: [
    {
      to: '/developer',
      label: 'Developer',
      icon: Code2,
      keywords: ['api keys', 'webhooks', 'mcp', 'automation', 'zapier', 'integrations', 'developer'],
    },
    {
      to: '/developer/webhooks',
      label: 'Webhooks',
      icon: Webhook,
      keywords: ['webhook endpoints', 'zapier', 'make', 'n8n', 'events', 'deliveries', 'signing secret'],
      paletteOnly: true,
    },
    {
      to: '/developer/mcp',
      label: 'AI assistants (MCP)',
      icon: Bot,
      keywords: ['mcp', 'claude', 'chatgpt', 'cursor', 'ai assistant', 'model context protocol'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'developer', lazy: () => import('./pages/Keys') },
    { path: 'developer/keys', lazy: () => import('./pages/Keys') },
    { path: 'developer/webhooks', lazy: () => import('./pages/Webhooks') },
    { path: 'developer/webhooks/:endpointId', lazy: () => import('./pages/EndpointDetail') },
    { path: 'developer/mcp', lazy: () => import('./pages/Mcp') },
  ],
})
