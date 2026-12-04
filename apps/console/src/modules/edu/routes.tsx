import { GraduationCap } from 'lucide-react'
import { defineModule } from '../types'

/**
 * edu — owlEDU, the merchant academy (D-663): courses by product with progress rings, the lesson player (markdown in
 * Bangla or English, quiz with instant feedback, then the next lesson), and the contextual "Learn" tips the shell
 * shows on each product area's main screens (components/LearnTip.tsx). Every role reads the academy and keeps its
 * own progress; authoring happens in owletly ops.
 */
export default defineModule({
  id: 'edu',
  nav: [
    { to: '/edu', label: 'Academy', icon: GraduationCap, keywords: ['learn', 'lessons', 'courses', 'tutorial', 'help', 'how to', 'training', 'owledu', 'শেখা'] },
  ],
  routes: [
    { path: 'edu', lazy: () => import('./pages/Academy') },
    { path: 'edu/courses/:courseRef', lazy: () => import('./pages/Course') },
    { path: 'edu/lessons/:lessonRef', lazy: () => import('./pages/Lesson') },
  ],
})
