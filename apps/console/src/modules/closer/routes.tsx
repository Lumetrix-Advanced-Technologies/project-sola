import { Megaphone, MessagesSquare, Sparkles } from 'lucide-react'
import { defineModule } from '../types'

/**
 * closer — the AI agent inbox, the "Try the agent" sandbox and broadcasts. The sidebar shows one entry
 * (the shell groups closer · crm · sales · checkout); the other pages are tabs inside the area and
 * reachable from the command palette.
 */
export default defineModule({
  id: 'closer',
  nav: [
    { to: '/closer', label: 'Inbox', icon: MessagesSquare, keywords: ['messenger', 'whatsapp', 'instagram', 'chat', 'ai agent', 'conversations'] },
    {
      to: '/closer/try',
      label: 'Try the agent',
      icon: Sparkles,
      keywords: ['sandbox', 'test', 'demo', 'ai agent', 'chat', 'banglish'],
      paletteOnly: true,
    },
    { to: '/closer/broadcasts', label: 'Broadcasts', icon: Megaphone, keywords: ['campaign', 'bulk message', 'template', 'whatsapp'], paletteOnly: true },
  ],
  routes: [
    { path: 'closer', lazy: () => import('./pages/Inbox') },
    { path: 'closer/c/:conversationId', lazy: () => import('./pages/Inbox') },
    { path: 'closer/try', lazy: () => import('./pages/Sandbox') },
    { path: 'closer/broadcasts', lazy: () => import('./pages/Broadcasts') },
    { path: 'closer/broadcasts/:broadcastId', lazy: () => import('./pages/BroadcastDetail') },
  ],
})
