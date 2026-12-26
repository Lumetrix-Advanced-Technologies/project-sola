import { FlaskConical, ListChecks, PhoneCall, ShieldAlert, ShieldCheck, Target, Truck } from 'lucide-react'
import { defineModule } from '../types'

/**
 * shield — COD order risk: the risk dashboard, every assessment with its explainable score and the audited
 * override, the what-if simulator, the verification queue (voice calls, advance fees, manual review),
 * dispatch (book parcels, track them), customer reports and the score's calibration. The sidebar shows one entry; the rest are
 * tabs inside the area and reachable from the command palette.
 */
export default defineModule({
  id: 'shield',
  nav: [
    { to: '/shield', label: 'Order risk', icon: ShieldCheck, keywords: ['fraud', 'cod', 'risk', 'refusal', 'rto', 'shield', 'dashboard'] },
    {
      to: '/shield/assessments',
      label: 'Risk assessments',
      icon: ListChecks,
      keywords: ['score', 'risk score', 'reason codes', 'override', 'fraud'],
      paletteOnly: true,
    },
    {
      to: '/shield/verification',
      label: 'Verification queue',
      icon: PhoneCall,
      keywords: ['voice confirmation', 'call', 'advance fee', 'bkash', 'nagad', 'manual review'],
      paletteOnly: true,
    },
    {
      to: '/shield/dispatch',
      label: 'Dispatch',
      icon: Truck,
      keywords: ['courier', 'parcel', 'steadfast', 'pathao', 'redx', 'tracking', 'shipment'],
      paletteOnly: true,
    },
    { to: '/shield/reports', label: 'Customer reports', icon: ShieldAlert, keywords: ['blacklist', 'report customer', 'refused'], paletteOnly: true },
    {
      to: '/shield/simulate',
      label: 'What-if score',
      icon: FlaskConical,
      keywords: ['simulate', 'simulator', 'demo', 'try score', 'what if'],
      paletteOnly: true,
    },
    {
      to: '/shield/calibration',
      label: 'Risk calibration',
      icon: Target,
      keywords: ['calibration', 'brier', 'accuracy', 'how good is the score', 'reliability'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'shield', lazy: () => import('./pages/Overview') },
    { path: 'shield/assessments', lazy: () => import('./pages/Assessments') },
    { path: 'shield/assessments/:assessmentId', lazy: () => import('./pages/AssessmentDetail') },
    { path: 'shield/orders/:orderId', lazy: () => import('./pages/AssessmentDetail') },
    { path: 'shield/verification', lazy: () => import('./pages/Verification') },
    { path: 'shield/dispatch', lazy: () => import('./pages/Dispatch') },
    { path: 'shield/reports', lazy: () => import('./pages/Reports') },
    { path: 'shield/simulate', lazy: () => import('./pages/Simulator') },
    { path: 'shield/calibration', lazy: () => import('./pages/Calibration') },
  ],
})
