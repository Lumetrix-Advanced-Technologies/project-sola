import { Activity, BookMarked, Building2, FlaskConical, Gauge, GraduationCap, Landmark, LayoutGrid, ListChecks, MessageSquareText, Percent, Plug, ReceiptText, Route, ScrollText, Server, ShieldCheck, Siren, Tags, type LucideIcon } from 'lucide-react'

export interface OpsNavItem {
  to: string
  label: string
  icon: LucideIcon
  /** What an operator does here (page description + palette keywords). */
  description: string
  keywords?: string[]
  /** Owning product, when the section belongs to one (its colour marks the active item). */
  product?: 'edu'
}

/** Control-plane sections (contract §11), in sidebar order. */
export const OPS_NAV: OpsNavItem[] = [
  { to: '/', label: 'Overview', icon: Gauge, description: 'Platform health at a glance: modules, queues, incidents.' },
  { to: '/modules', label: 'Modules', icon: LayoutGrid, description: 'Every module of every Owletly product, from its manifest: settings, flags, actions, kill switches and health.', keywords: ['manifest', 'settings', 'flags', 'kill switch', 'owlerp', 'owlkeeper', 'owllive', 'owledu', 'owlxr'] },
  {
    to: '/alpha',
    label: 'Alpha',
    icon: FlaskConical,
    description: 'The internal alpha: create tester workspaces, add testers, keep the console access list, see the operators and how to go live.',
    keywords: ['testers', 'allow list', 'allowlist', 'access list', 'invite', 'one-time password', 'operators', 'two-step', 'graduate', 'live'],
  },
  {
    to: '/feedback',
    label: 'Feedback',
    icon: MessageSquareText,
    description: 'Testers’ in-app reports from every workspace: sort them daily, set severity, owner and bug number, and tell the tester.',
    keywords: ['reports', 'bugs', 'triage', 'testers', 'screenshot', 'a-19'],
  },
  { to: '/tenants', label: 'Tenants', icon: Building2, description: 'Businesses on Owletly: plan, status and which modules each one has on.', keywords: ['workspaces', 'merchants'] },
  {
    to: '/privacy',
    label: 'Privacy',
    icon: ShieldCheck,
    description: 'Merchants’ privacy requests: workspace exports and closures (30-day deletion), purges that are waiting, and cancelling a closure on the owner’s request to privacy@.',
    keywords: ['data subject', 'erasure', 'export', 'close workspace', 'deletion', 'pdpo', 'app', 'privacy@', 'e7'],
  },
  {
    to: '/connect',
    label: 'Connect',
    icon: Plug,
    description: 'Owletly connect across every workspace: each platform’s flag and live gate, the connections and their health, Owletly’s app credentials, Meta, and the open platform (API keys, webhooks, MCP).',
    keywords: ['channels', 'shopify', 'woocommerce', 'daraz', 'amazon', 'whop', 'google', 'aliexpress', 'meta', 'facebook', 'instagram', 'whatsapp', 'webhooks', 'mcp', 'api keys', 'app credentials', 'rewrap'],
  },
  {
    to: '/academy',
    label: 'Academy',
    icon: GraduationCap,
    product: 'edu',
    description: 'owlEDU: write and publish the lessons, quizzes and tips every workspace learns from, in Bangla and English.',
    keywords: ['owledu', 'edu', 'lessons', 'courses', 'quiz', 'learning', 'tips', 'starter'],
  },
  {
    to: '/payments/contingency',
    label: 'Payments',
    icon: Route,
    description: 'The Bangladesh contingency: if bKash or Nagad rejects Owletly, switch it off and open card payments for shoppers (SSLCommerz) and for Owletly’s own subscriptions (Stripe).',
    keywords: ['bangladesh contingency', 'bkash', 'nagad', 'sslcommerz', 'card', 'rejected', 'kill', 'counsel', 'flags'],
  },
  {
    to: '/pricing',
    label: 'Pricing',
    icon: Tags,
    description: 'The modules Owletly sells: monthly prices per currency (tax included), bundles and pilot terms, and the founders’ approval of them.',
    keywords: ['catalogue', 'catalog', 'modules', 'prices', 'bundles', 'pilot', 'proposal', 'approval', 'per-module billing'],
  },
  {
    to: '/billing',
    label: 'Billing desk',
    icon: ReceiptText,
    description: 'Owletly’s own billing queues that wait for a person: VAT withholding declarations and Mushak-6.6 certificates, and refunds of duplicate payments.',
    keywords: ['withholding', 'mushak', 'vds', 'certificate', 'chaser', 'refunds', 'duplicate payment', 'credit'],
  },
  { to: '/revenue', label: 'Revenue', icon: Landmark, description: 'Owletly’s own subscription revenue: a converted total, Lumetrix’s settlement accounts (bKash, Nagad, Stripe) per currency, with FX rates and the month-end close in AUD.', keywords: ['billing', 'mrr', 'arr', 'fx', 'bkash', 'nagad', 'stripe', 'lumetrix', 'csv', 'aud', 'month end', 'close month', 'rba', 'bangladesh bank'] },
  { to: '/tax', label: 'Tax', icon: Percent, description: 'VAT and GST per market, locked to each country: rates with sources, operator overrides, scheduled rate changes with notice and tax collected.', keywords: ['vat', 'gst', 'mushak', 'regime', 'country', 'rate change', 'finance act', 'notice'] },
  { to: '/jobs', label: 'Jobs', icon: ListChecks, description: 'Background jobs by status, with retry for the failed ones.', keywords: ['queue', 'retry', 'workers'] },
  { to: '/events', label: 'Events & Outbox', icon: Activity, description: 'Recent domain events, outbox lag and failed deliveries you can replay.', keywords: ['outbox', 'nats', 'replay'] },
  { to: '/audit', label: 'Audit', icon: ScrollText, description: 'Who changed what, when, and from where. Read-only.', keywords: ['log', 'history'] },
  { to: '/incidents', label: 'Incidents', icon: Siren, description: 'Open incidents, their timeline and the postmortem link.', keywords: ['outage', 'sev'] },
  { to: '/kb', label: 'Knowledge Base', icon: BookMarked, description: 'Architecture, ADRs, runbooks and the bug log, straight from kb/.', keywords: ['docs', 'adr', 'runbook'] },
  { to: '/system', label: 'System', icon: Server, description: 'Versions, uptime and the status of Postgres, NATS, Redis and the AI service (owletly-brain).', keywords: ['version', 'database', 'redis', 'brain'] },
]

export function isActivePath(pathname: string, to: string): boolean {
  if (to === '/') return pathname === '/'
  if (to.startsWith('/payments/')) return pathname === '/payments' || pathname.startsWith('/payments/')
  return pathname === to || pathname.startsWith(`${to}/`)
}

/** The nav item that owns a path (deepest match), for page titles and the command palette. */
export function navItemFor(pathname: string): OpsNavItem | undefined {
  return OPS_NAV.find((n) => n.to !== '/' && isActivePath(pathname, n.to)) ?? (pathname === '/' ? OPS_NAV[0] : undefined)
}

/** Browser tab title for a path: "Academy · owletly ops"; the overview is just "owletly ops". */
export function documentTitle(pathname: string): string {
  const item = navItemFor(pathname)
  return !item || item.to === '/' ? 'Owletly ops' : `${item.label} · Owletly ops`
}
