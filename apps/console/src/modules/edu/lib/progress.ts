import type { ProductId } from '@owletly/ui'
import type { Course, CourseDetail, EduLanguage, EduProduct, LessonSummary, Streak } from '@owletly/sdk/modules/edu'
import { bnDigits } from './lang'

/** Academy product → owletly brand product (the parent and its payment rails both wear the owl teal). */
export function brandProduct(p: EduProduct): ProductId {
  return p === 'owletly' || p === 'payments' ? 'platform' : p
}

/** Family order for the course shelves: the parent first (getting started), then the five products, then payments. */
export const SHELF_ORDER: readonly EduProduct[] = ['owletly', 'erp', 'keeper', 'live', 'edu', 'xr', 'payments']

export const SHELF_TITLE: Record<EduProduct, { en: string; bn: string }> = {
  owletly: { en: 'Getting started', bn: 'শুরু করা' },
  erp: { en: 'Business, stock and accounts', bn: 'ব্যবসা, স্টক ও হিসাব' },
  keeper: { en: 'AI sales agent', bn: 'এআই সেলস এজেন্ট' },
  live: { en: 'Live selling', bn: 'লাইভ সেলিং' },
  edu: { en: 'Learning', bn: 'শেখা' },
  xr: { en: 'AR try-on and 3D', bn: 'এআর ট্রাই-অন ও থ্রিডি' },
  payments: { en: 'Payments', bn: 'পেমেন্ট' },
}

export interface Shelf {
  product: EduProduct
  courses: Course[]
}

/** Courses grouped by product in family order, each shelf in the authors' order. Empty shelves are dropped. */
export function shelves(courses: readonly Course[]): Shelf[] {
  const by = new Map<EduProduct, Course[]>()
  for (const c of courses) {
    const list = by.get(c.product) ?? []
    list.push(c)
    by.set(c.product, list)
  }
  const known = SHELF_ORDER.filter((p) => by.has(p)).map((p) => ({ product: p, courses: sortCourses(by.get(p)!) }))
  // a product the console does not know yet still shows, after the known ones
  const unknown = [...by.keys()].filter((p) => !SHELF_ORDER.includes(p)).map((p) => ({ product: p, courses: sortCourses(by.get(p)!) }))
  return [...known, ...unknown]
}

function sortCourses(list: Course[]): Course[] {
  return [...list].sort((a, b) => a.position - b.position || a.slug.localeCompare(b.slug))
}

/** 0–100, clamped and rounded (the server sends percent; derive it when it is missing). */
export function percentOf(done: number, total: number): number {
  if (!total || total <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((done / total) * 100)))
}

/** SVG ring geometry: circumference and the dash offset that leaves `percent` drawn. */
export function ring(percent: number, radius: number): { circumference: number; offset: number } {
  const p = Number.isFinite(percent) ? Math.max(0, Math.min(100, percent)) : 0
  const circumference = 2 * Math.PI * radius
  return { circumference, offset: circumference * (1 - p / 100) }
}

/** Where a course should open: the first lesson not completed, else the first lesson (review). */
export function resumeLesson(course: Pick<CourseDetail, 'lesson_list'>): LessonSummary | undefined {
  const list = [...course.lesson_list].sort((a, b) => a.position - b.position)
  return list.find((l) => l.status !== 'completed') ?? list[0]
}

/** The lesson after `lessonId` in the course outline (by position), if any. */
export function lessonAfter(course: Pick<CourseDetail, 'lesson_list'> | undefined, lessonId: string): LessonSummary | undefined {
  if (!course) return undefined
  const list = [...course.lesson_list].sort((a, b) => a.position - b.position)
  const i = list.findIndex((l) => l.id === lessonId)
  return i >= 0 ? list[i + 1] : undefined
}

/** "Start course" / "Continue" / "Review" for a course's main button. */
export function courseAction(c: Pick<Course, 'status'>, lang: EduLanguage): string {
  if (lang === 'bn') return c.status === 'completed' ? 'আবার দেখুন' : c.status === 'in_progress' ? 'চালিয়ে যান' : 'কোর্স শুরু করুন'
  return c.status === 'completed' ? 'Review' : c.status === 'in_progress' ? 'Continue' : 'Start course'
}

/** The streak in words. A streak counts while the last learning day is today or yesterday (server rule). */
export function streakLabel(s: Pick<Streak, 'current' | 'active_today'> | undefined, lang: EduLanguage): string {
  const n = s?.current ?? 0
  if (lang === 'bn') {
    if (n === 0) return 'আজ একটি পাঠ দিয়ে ধারা শুরু করুন'
    return `${bnDigits(n)} দিনের ধারা${s?.active_today ? '' : '। আজ একটি পাঠ পড়লে চালু থাকবে'}`
  }
  if (n === 0) return 'Start a streak with one lesson today'
  return `${n}-day streak${s?.active_today ? '' : '. One lesson today keeps it going'}`
}

/** The line under the streak number: what keeps it going (the number itself is shown beside the words). */
export function streakHint(s: Pick<Streak, 'current' | 'active_today'> | undefined, lang: EduLanguage): string {
  const n = s?.current ?? 0
  if (lang === 'bn') {
    if (n === 0) return 'আজ একটি পাঠ দিয়ে ধারা শুরু করুন।'
    return s?.active_today ? 'আজকের পাঠ হয়ে গেছে। কাল আবার আসুন।' : 'আজ একটি পাঠ পড়লে ধারা চালু থাকবে।'
  }
  if (n === 0) return 'Start a streak with one lesson today.'
  return s?.active_today ? 'You learned today. Come back tomorrow to keep it going.' : 'One lesson today keeps it going.'
}
