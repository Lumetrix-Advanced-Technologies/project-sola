import { useCallback, useSyncExternalStore } from 'react'
import { safeStorage } from '@owletly/ui'
import type { PilotMode, PilotProposalStatus } from '@owletly/sdk/modules/pilot'

/**
 * The Autopilot pages' copy in Bangla and English (the owner picks; kept in this browser). Bangla is written for a
 * shop owner reading on a phone: short, plain, no jargon; the action names come from the server in English and keep
 * their English title beside the Bangla one.
 */
export type PilotLang = 'bn' | 'en'

const KEY = 'owletly.console.pilot.lang'
const listeners = new Set<() => void>()

function stored(): PilotLang | null {
  const v = safeStorage.get(KEY)
  return v === 'bn' || v === 'en' ? v : null
}

function subscribe(cb: () => void): () => void {
  listeners.add(cb)
  return () => listeners.delete(cb)
}

/** [language, setLanguage]: the owner's pick, else Bangla for a Bangladeshi workspace and English elsewhere. */
export function usePilotLang(fallback: PilotLang): [PilotLang, (l: PilotLang) => void] {
  const v = useSyncExternalStore(subscribe, stored, () => null)
  const set = useCallback((l: PilotLang) => {
    safeStorage.set(KEY, l)
    for (const fn of listeners) fn()
  }, [])
  return [v ?? fallback, set]
}

const BN_DIGITS = '০১২৩৪৫৬৭৮৯'

/** Latin digits → Bengali digits in Bangla copy. */
export function digits(v: number | string, lang: PilotLang): string {
  return lang === 'bn' ? String(v).replace(/[0-9]/g, (d) => BN_DIGITS[Number(d)]!) : String(v)
}

export const MODE_LABEL: Record<PilotLang, Record<PilotMode, string>> = {
  en: { off: 'Off', dry_run: 'Dry run', suggest: 'Suggest', approve: 'Ask me first', act: 'Act on its own' },
  bn: { off: 'বন্ধ', dry_run: 'মহড়া', suggest: 'পরামর্শ দেবে', approve: 'আগে আমাকে জিজ্ঞেস করবে', act: 'নিজেই করবে' },
}

export const MODE_HELP: Record<PilotLang, Record<PilotMode, string>> = {
  en: {
    off: 'The autopilot does nothing with this action.',
    dry_run: 'It records what it would have done, and does nothing. Seven days of this before it may act on its own.',
    suggest: 'It shows you what it would do; you do it yourself.',
    approve: 'It does it once you or another approver says yes.',
    act: 'It does it and tells you. Limits and quiet hours still apply.',
  },
  bn: {
    off: 'এই কাজে অটোপাইলট কিছুই করবে না।',
    dry_run: 'কী করত তা শুধু লিখে রাখবে, কিছু করবে না। নিজে থেকে করার আগে সাত দিন মহড়া লাগবে।',
    suggest: 'কী করা উচিত দেখাবে; কাজটা আপনি নিজে করবেন।',
    approve: 'আপনি বা অন্য অনুমোদনকারী হ্যাঁ বললে তবেই করবে।',
    act: 'নিজেই করবে আর আপনাকে জানাবে। সীমা আর নীরব সময় তখনও মানবে।',
  },
}

export const COPY = {
  en: {
    title: 'Autopilot policies',
    description:
      'Choose what the autopilot may do for you, action by action. Everything starts off. It only ever uses the same buttons and permissions your team uses, and every step is in the audit log.',
    flagOff: 'The autopilot is switched off for this workspace. Your policies are kept and apply once it is switched on.',
    flagOn: 'The autopilot is on.',
    planNoAct: 'Your plan lets the autopilot suggest and ask for approval. Acting on its own comes with the ERP plan and above.',
    planAct: 'Your plan includes acting on its own.',
    threshold: (amount: string) => `Money going out above ${amount} always waits for an approval with two-step login, whatever the policy says.`,
    dryRunRule:
      'An action may act on its own only after seven days of dry run under the limits it keeps: switching it off, or lifting one of its limits, starts the seven days again.',
    branchRule:
      "A branch's policy can only be stricter than the whole workspace's: the workspace's mode and limits always apply, and switching the workspace off switches every branch off.",
    capped: (mode: string) => `Held to the workspace's policy: ${mode}`,
    branchHelp: "The workspace's mode, limits and quiet hours still apply in this branch; this policy can only make it stricter.",
    held: 'Set by an owner or admin: you can make it stricter, not looser, and you cannot remove it.',
    actPlanAsks: 'Your plan no longer includes acting on its own: until it does, this action asks for approval first.',
    workspace: 'Whole workspace',
    branch: 'Branch',
    edit: 'Change',
    addBranch: 'Policy for a branch',
    removeBranch: 'Remove branch policy',
    moneyOut: 'Money out',
    limits: 'Limits',
    noLimits: 'No limits',
    perAction: (v: string) => `up to ${v} each`,
    perDayCount: (n: string) => `${n} a day`,
    perDayAmount: (v: string) => `${v} a day`,
    quiet: (s: string, e: string) => `quiet ${s}–${e}`,
    dryRunDays: (n: string) => `${n} of 7 dry-run days`,
    actReady: 'Ready to act',
    readOnly: 'You can see these policies. An owner or admin changes them.',
    dialogTitle: (title: string) => `Autopilot: ${title}`,
    mode: 'What the autopilot does',
    maxAmount: 'Most per action',
    dailyCount: 'Most actions a day',
    dailyAmount: 'Most in a day',
    amountHelp: 'Leave empty for no limit. Above a limit the autopilot does nothing.',
    quietStart: 'Quiet from',
    quietEnd: 'Quiet until',
    quietHelp: 'In these hours it does not act on its own; it waits until they end.',
    branchPick: 'Branch',
    override: 'Let it act now, without the seven dry-run days',
    overrideReason: 'Why (kept in the audit log)',
    overrideOwner: 'Only an owner can skip the dry run.',
    actLocked: 'Not on your plan',
    actNotReady: (n: string) => `Needs seven days of dry run first (${n} so far).`,
    actLimitsLifted: 'Lifting a limit means seven new days of dry run before it may act on its own under the new limits.',
    save: 'Save policy',
    cancel: 'Cancel',
    saved: 'Policy saved',
    removed: 'Branch policy removed',
    failed: 'Not saved',
    lang: 'Language',
    // the safety stops (C7)
    stop: 'Stop the autopilot',
    stopHelp: 'One tap switches every action off for the whole workspace, at once. Nothing it already did is undone.',
    stopConfirm: 'Stop now: every action off',
    stopped: (who: string, when: string) => `Stopped by ${who} on ${when}. Every action is off.`,
    stoppedToast: 'The autopilot is stopped',
    release: 'Release the stop',
    releaseHelp: "Only an owner releases it. Every action stays off and the stop cleared its dry run: switch each one on again (acting on its own needs seven new dry-run days, or an owner's override).",
    releasedToast: 'Stop released: switch actions on again one by one',
    paused: 'Paused after an unusual day',
    pausedWhy: (what: string) => `The autopilot stopped this action itself: ${what}.`,
    pausedIncident: (code: string) => `Owletly's operators were told (${code}).`,
    resume: 'Resume',
    resumedToast: 'Action resumed',
    // help (C8) and what it costs (C10, D-1681)
    helpTitle: 'How the autopilot works',
    help: [
      'It only does what is on its closed list of actions, with the same buttons and permissions a person on your team uses. Nothing a customer writes in a note, a chat or a product description can make it do anything else.',
      'Every action starts off. Try it in dry run first: it records what it would have done, and for how much, on the Activity page. Acting on its own needs seven days of dry run (or an owner’s reason, kept in the audit log).',
      '“Ask me first” sends you and your admins an urgent email and SMS with a link. Money going out above the two-step amount is approved only after signing in with two-step login, and by someone other than the person who set the policy when you have two owners or admins.',
      'An unusual day (far more actions or a much bigger amount than usual) pauses the action by itself and tells you. Stop the autopilot here, or with the link in your daily digest: one tap switches every action off.',
    ],
    costTitle: 'What it costs',
    cost: 'The autopilot uses no action tokens of its own. An action it takes costs only what the same action costs when a person takes it (an SMS or a confirmation call still uses its tokens). Suggestions, dry run, the approvals inbox and the digest are on every plan; acting on its own comes with the ERP and ERP Pro plans.',
    helpMore: 'Every step it takes is in the audit log under “agent”, with the proposal it came from.',
  },
  bn: {
    title: 'অটোপাইলট নীতি',
    description:
      'প্রতিটি কাজ ধরে ঠিক করুন অটোপাইলট আপনার হয়ে কী করতে পারবে। শুরুতে সব বন্ধ। আপনার টিম যে বোতাম আর অনুমতি ব্যবহার করে, এটি শুধু সেগুলোই ব্যবহার করে, আর প্রতিটি ধাপ অডিট লগে থাকে।',
    flagOff: 'এই ওয়ার্কস্পেসে অটোপাইলট এখন বন্ধ। আপনার নীতিগুলো রাখা আছে; চালু হলে সেগুলো মেনে চলবে।',
    flagOn: 'অটোপাইলট চালু আছে।',
    planNoAct: 'আপনার প্ল্যানে অটোপাইলট পরামর্শ দিতে ও অনুমোদন চাইতে পারে। নিজে থেকে করার সুবিধা ERP প্ল্যান ও তার উপরে।',
    planAct: 'আপনার প্ল্যানে নিজে থেকে করার সুবিধা আছে।',
    threshold: (amount: string) => `${amount}-এর বেশি টাকা বাইরে গেলে নীতি যা-ই বলুক, দুই ধাপের লগইনসহ অনুমোদনের অপেক্ষা করবে।`,
    dryRunRule: 'একই সীমায় সাত দিন মহড়ার পরেই কোনো কাজ নিজে থেকে করা যাবে: কাজটি বন্ধ করলে বা কোনো সীমা তুলে দিলে সাত দিন আবার শুরু হয়।',
    branchRule:
      'শাখার নীতি পুরো ওয়ার্কস্পেসের নীতির চেয়ে শুধু কড়া হতে পারে: ওয়ার্কস্পেসের ধরন আর সীমা সবসময় মানা হয়, আর ওয়ার্কস্পেস বন্ধ করলে সব শাখা বন্ধ হয়।',
    capped: (mode: string) => `ওয়ার্কস্পেসের নীতি অনুযায়ী: ${mode}`,
    branchHelp: 'এই শাখাতেও ওয়ার্কস্পেসের ধরন, সীমা আর নীরব সময় মানা হবে; এই নীতি শুধু আরও কড়া করতে পারে।',
    held: 'মালিক বা অ্যাডমিন এটি ঠিক করেছেন: আপনি এটি আরও কড়া করতে পারেন, ঢিলা করতে বা সরাতে পারবেন না।',
    actPlanAsks: 'আপনার প্ল্যানে এখন নিজে থেকে করার সুবিধা নেই: যতদিন নেই, এই কাজ আগে অনুমোদন চাইবে।',
    workspace: 'পুরো ওয়ার্কস্পেস',
    branch: 'শাখা',
    edit: 'বদলান',
    addBranch: 'শাখার জন্য নীতি',
    removeBranch: 'শাখার নীতি সরান',
    moneyOut: 'টাকা বাইরে যায়',
    limits: 'সীমা',
    noLimits: 'কোনো সীমা নেই',
    perAction: (v: string) => `প্রতিবার সর্বোচ্চ ${v}`,
    perDayCount: (n: string) => `দিনে ${n}টি`,
    perDayAmount: (v: string) => `দিনে ${v}`,
    quiet: (s: string, e: string) => `নীরব ${s}–${e}`,
    dryRunDays: (n: string) => `৭ দিনের মধ্যে ${n} দিন মহড়া`,
    actReady: 'নিজে করতে প্রস্তুত',
    readOnly: 'আপনি নীতিগুলো দেখতে পারেন। মালিক বা অ্যাডমিন এগুলো বদলান।',
    dialogTitle: (title: string) => `অটোপাইলট: ${title}`,
    mode: 'অটোপাইলট কী করবে',
    maxAmount: 'প্রতিবার সর্বোচ্চ',
    dailyCount: 'দিনে সর্বোচ্চ কতবার',
    dailyAmount: 'দিনে সর্বোচ্চ মোট',
    amountHelp: 'সীমা না চাইলে ফাঁকা রাখুন। সীমার বেশি হলে অটোপাইলট কিছুই করবে না।',
    quietStart: 'নীরব শুরু',
    quietEnd: 'নীরব শেষ',
    quietHelp: 'এই সময়ে নিজে থেকে কিছু করবে না; সময় শেষ হলে করবে।',
    branchPick: 'শাখা',
    override: 'সাত দিনের মহড়া ছাড়াই এখনই নিজে করতে দিন',
    overrideReason: 'কেন (অডিট লগে থাকবে)',
    overrideOwner: 'শুধু মালিক মহড়া বাদ দিতে পারেন।',
    actLocked: 'আপনার প্ল্যানে নেই',
    actNotReady: (n: string) => `আগে সাত দিন মহড়া লাগবে (এ পর্যন্ত ${n} দিন)।`,
    actLimitsLifted: 'সীমা তুলে দিলে নতুন সীমায় নিজে থেকে করার আগে আবার সাত দিন মহড়া লাগবে।',
    save: 'নীতি সংরক্ষণ',
    cancel: 'বাতিল',
    saved: 'নীতি সংরক্ষিত',
    removed: 'শাখার নীতি সরানো হয়েছে',
    failed: 'সংরক্ষণ হয়নি',
    lang: 'ভাষা',
    stop: 'অটোপাইলট বন্ধ করুন',
    stopHelp: 'এক ট্যাপে পুরো ওয়ার্কস্পেসের সব কাজ এখনই বন্ধ হবে। আগে যা করেছে তা বদলাবে না।',
    stopConfirm: 'এখনই বন্ধ: সব কাজ বন্ধ',
    stopped: (who: string, when: string) => `${when}-এ ${who} বন্ধ করেছেন। সব কাজ বন্ধ।`,
    stoppedToast: 'অটোপাইলট বন্ধ হয়েছে',
    release: 'বন্ধ তুলে নিন',
    releaseHelp: 'শুধু মালিক তুলে নিতে পারেন। সব কাজ বন্ধই থাকবে, আর বন্ধ করায় মহড়ার হিসাব মুছে গেছে: একটি একটি করে আবার চালু করুন (নিজে করতে নতুন করে সাত দিন মহড়া লাগবে, অথবা মালিকের অনুমতি)।',
    releasedToast: 'বন্ধ তুলে নেওয়া হয়েছে: কাজগুলো একে একে চালু করুন',
    paused: 'অস্বাভাবিক দিনের পর থামানো',
    pausedWhy: (what: string) => `অটোপাইলট নিজেই এই কাজ থামিয়েছে: ${what}।`,
    pausedIncident: (code: string) => `Owletly-র অপারেটরদের জানানো হয়েছে (${code})।`,
    resume: 'আবার চালু',
    resumedToast: 'কাজ আবার চালু হয়েছে',
    helpTitle: 'অটোপাইলট কীভাবে কাজ করে',
    help: [
      'এটি শুধু নির্দিষ্ট তালিকার কাজগুলোই করে, আপনার টিমের একজন মানুষ যে বোতাম আর অনুমতি ব্যবহার করেন সেগুলো দিয়েই। কাস্টমার নোটে, চ্যাটে বা পণ্যের বিবরণে যা-ই লিখুক, তাতে এটি অন্য কিছু করবে না।',
      'শুরুতে সব কাজ বন্ধ। আগে মহড়ায় চালিয়ে দেখুন: কী করত আর কত টাকার, তা কার্যকলাপ পাতায় লিখে রাখে। নিজে থেকে করতে সাত দিনের মহড়া লাগে (অথবা মালিকের কারণসহ অনুমতি, যা অডিট লগে থাকে)।',
      '“আগে আমাকে জিজ্ঞেস করবে” হলে আপনাকে ও অ্যাডমিনদের লিংকসহ জরুরি ইমেইল আর এসএমএস যায়। দুই ধাপের সীমার বেশি টাকা বাইরে গেলে অনুমোদন দিতে দুই ধাপের লগইন লাগে, আর দুজন মালিক বা অ্যাডমিন থাকলে নীতি যিনি ঠিক করেছেন তিনি ছাড়া অন্য কেউ অনুমোদন দেবেন।',
      'অস্বাভাবিক দিনে (স্বাভাবিকের চেয়ে অনেক বেশি কাজ বা অনেক বড় অঙ্ক) কাজটি নিজেই থেমে যায় আর আপনাকে জানায়। এখান থেকে বা প্রতিদিনের সারাংশের লিংক থেকে অটোপাইলট বন্ধ করুন: এক ট্যাপে সব কাজ বন্ধ।',
    ],
    costTitle: 'খরচ কত',
    cost: 'অটোপাইলট নিজের জন্য কোনো অ্যাকশন টোকেন নেয় না। এটি যে কাজ করে, একজন মানুষ সেই কাজ করলে যা খরচ হতো শুধু তা-ই লাগে (এসএমএস বা নিশ্চিতকরণ কলে তার টোকেন লাগবেই)। পরামর্শ, মহড়া, অনুমোদনের তালিকা আর সারাংশ সব প্ল্যানে আছে; নিজে থেকে করার সুবিধা ERP ও ERP Pro প্ল্যানে।',
    helpMore: 'এর প্রতিটি ধাপ অডিট লগে “agent” নামে থাকে, কোন প্রস্তাব থেকে এসেছে তা-সহ।',
  },
}

/** What the anomaly stop saw (C7), from the pause's numbers. */
export function pausedText(reason: string | undefined, d: Record<string, number | string> | undefined, lang: PilotLang): string {
  const n = (k: string) => digits(String(d?.[k] ?? '?'), lang)
  const amt = (k: string) => (typeof d?.[k] === 'number' && typeof d?.currency === 'string' ? formatMoney(d[k] as number, d.currency, lang) : n(k))
  switch (reason) {
    case 'anomaly_single_amount':
      return lang === 'bn'
        ? `একটি লেনদেন ${amt('amount_minor')}, অনুমোদিত সবচেয়ে বড়টির (${amt('largest_approved_minor')}) দ্বিগুণের বেশি`
        : `one amount of ${amt('amount_minor')}, more than twice the largest approved (${amt('largest_approved_minor')})`
    case 'anomaly_day_count':
      return lang === 'bn'
        ? `আজ ${n('day_count')} বার, যেখানে গত সাত দিনে দিনে গড়ে ${n('baseline_per_day')} বার`
        : `${n('day_count')} times today, against about ${n('baseline_per_day')} a day over the last seven days`
    case 'anomaly_day_amount':
      return lang === 'bn' ? `আজ ${amt('day_amount_minor')}, সাধারণ দিনের তিন গুণের বেশি` : `${amt('day_amount_minor')} today, more than three times a usual day`
  }
  return lang === 'bn' ? 'অস্বাভাবিক একটি দিন' : 'an unusual day'
}

/** What a refusal from the server means, in the owner's words (the problem's own message otherwise). */
export const PROBLEM_TEXT: Record<PilotLang, Record<string, string>> = {
  en: {
    plan_without_act: 'Acting on its own comes with the ERP plan and above.',
    dry_run_required: 'This action needs seven days of dry run before it may act on its own.',
    owner_override_only: 'Only an owner can let it act without the dry run.',
    agent_giver_required: 'An owner or admin needs to switch this action on for the workspace first.',
    branch_forbidden: 'This branch is not one of yours.',
    branch_archived: 'This branch is archived: its policy can only be switched off or removed.',
    owner_held: "An owner or admin set this branch's policy: you can only make it stricter (a lower mode, the same or tighter limits, the same quiet hours).",
    permission_denied: 'You cannot switch this on: you do not have this permission yourself.',
    version_conflict: 'Someone changed this policy just now. The page is up to date; try again.',
    approval_decided: 'Someone decided this one just now. The page is up to date.',
    approval_expired: 'Nobody answered in time: nothing was done.',
    mfa_required: 'Money going out above the two-step amount is approved only after signing in with two-step login.',
    person_required: 'Only a signed-in person approves what the autopilot proposes.',
    different_approver_required: 'You set the policy that lets the autopilot ask for this: another owner or admin approves it.',
    owner_only: 'Only an owner releases a stopped autopilot.',
    not_stopped: 'The autopilot is not stopped.',
    not_paused: 'This action is not paused.',
  },
  bn: {
    plan_without_act: 'নিজে থেকে করার সুবিধা ERP প্ল্যান ও তার উপরে।',
    dry_run_required: 'নিজে থেকে করার আগে এই কাজে সাত দিন মহড়া লাগবে।',
    owner_override_only: 'শুধু মালিক মহড়া ছাড়া নিজে করতে দিতে পারেন।',
    agent_giver_required: 'আগে মালিক বা অ্যাডমিনকে পুরো ওয়ার্কস্পেসের জন্য কাজটি চালু করতে হবে।',
    branch_forbidden: 'এই শাখাটি আপনার নয়।',
    branch_archived: 'এই শাখাটি আর্কাইভ করা: এর নীতি শুধু বন্ধ করা বা সরানো যায়।',
    owner_held: 'এই শাখার নীতি মালিক বা অ্যাডমিন ঠিক করেছেন: আপনি শুধু আরও কড়া করতে পারেন (নিচের ধরন, একই বা কম সীমা, একই নীরব সময়)।',
    permission_denied: 'আপনি এটি চালু করতে পারবেন না: এই অনুমতি আপনার নিজেরই নেই।',
    version_conflict: 'এইমাত্র কেউ নীতিটি বদলেছেন। পাতা হালনাগাদ হয়েছে; আবার চেষ্টা করুন।',
    approval_decided: 'এইমাত্র কেউ এটির সিদ্ধান্ত নিয়েছেন। পাতা হালনাগাদ হয়েছে।',
    approval_expired: 'সময়মতো কেউ উত্তর দেননি: কিছুই করা হয়নি।',
    mfa_required: 'দুই ধাপের সীমার বেশি টাকা বাইরে গেলে দুই ধাপের লগইনে সাইন ইন করেই অনুমোদন করা যায়।',
    person_required: 'অটোপাইলটের প্রস্তাব শুধু সাইন ইন করা একজন মানুষ অনুমোদন করতে পারেন।',
    different_approver_required: 'যে নীতির কারণে অটোপাইলট এটি জিজ্ঞেস করছে তা আপনি ঠিক করেছেন: অন্য মালিক বা অ্যাডমিন এটি অনুমোদন করবেন।',
    owner_only: 'বন্ধ অটোপাইলট শুধু মালিক আবার তুলে নিতে পারেন।',
    not_stopped: 'অটোপাইলট বন্ধ নেই।',
    not_paused: 'এই কাজ থামানো নেই।',
  },
}

/** Bangla titles of the catalogue's actions (the server's titles are English). */
export const ACTION_TITLE_BN: Record<string, string> = {
  'closer.conversation.reply': 'চ্যাটে উত্তর',
  'sales.order.confirm': 'অর্ডার নিশ্চিত করা',
  'shield.order.hold': 'যাচাইয়ের জন্য অর্ডার আটকে রাখা',
  'shield.courier.book': 'কুরিয়ার বুক করা',
  'stock.purchase_order.send': 'খসড়া ক্রয় আদেশ পাঠানো',
  'connect.listing_draft.publish': 'লিস্টিং খসড়া প্রকাশ',
  'shield.advance.record_refund': 'রিফান্ড লিখে রাখা',
}

/** Major units typed by a person → minor units (two decimals: BDT, USD, AUD); null for empty, NaN for invalid. */
export function toMinor(s: string): number | null {
  const t = s.trim().replace(/,/g, '')
  if (!t) return null
  if (!/^\d+(\.\d{1,2})?$/.test(t)) return Number.NaN
  const [whole, frac = ''] = t.split('.')
  return Number(whole) * 100 + Number(frac.padEnd(2, '0'))
}

/** Minor units → the major-unit text of an amount field. */
export function fromMinor(v: number | null | undefined): string {
  if (v === null || v === undefined) return ''
  return v % 100 === 0 ? String(v / 100) : (v / 100).toFixed(2)
}

/** An amount for Bangla or English copy: ৳5,000 / ৳৫,০০০ (Indian grouping, as the console's Money does for BDT). */
export function formatMoney(minor: number, currency: string, lang: PilotLang): string {
  const major = (minor / 100).toLocaleString('en-IN', { minimumFractionDigits: minor % 100 === 0 ? 0 : 2, maximumFractionDigits: 2 })
  const sym = currency === 'BDT' ? '৳' : `${currency} `
  return sym + digits(major, lang)
}

/** The Activity page (C4): what the autopilot proposed and what became of it. */
export const ACTIVITY = {
  en: {
    title: 'Autopilot activity',
    description:
      'Everything the autopilot proposed, newest first: what it saw, what your policy decided and what happened. It only proposes from fixed rules, never from what a customer writes.',
    policies: 'Policies',
    activity: 'Activity',
    approvals: 'Approvals',
    filter: 'Show',
    all: 'Everything',
    empty: 'Nothing yet',
    emptyHelp: 'Switch an action on (a dry run is a good start) and its proposals appear here.',
    flagOff: 'The autopilot is switched off: it proposes nothing until it is on.',
    wouldHave: (o: string) => `Dry run: it would have ${o}`,
    amount: 'Amount',
    noAmount: 'No amount',
    runsAt: (t: string) => `Runs at ${t}`,
    replayed: 'Resumed after an interruption: the command had already run',
    attempts: (n: string) => `${n} attempts`,
    older: 'Older',
    newest: 'Newest',
    failed: 'Could not load the activity',
    rule: 'Rule',
    // the dry run's shadow log (C6)
    shadow: 'Dry run, the last seven days',
    shadowHelp: 'What the autopilot would have done, and for how much, while its actions are in dry run. Nothing here ran.',
    shadowLine: (n: string, what: string, amount: string) => `${n} × ${what}${amount ? `, ${amount}` : ''}`,
    shadowDays: (n: string) => `${n} of 7 dry-run days`,
    shadowReady: 'Ready to act on its own',
  },
  bn: {
    title: 'অটোপাইলটের কাজের খতিয়ান',
    description:
      'অটোপাইলট যা যা প্রস্তাব করেছে, নতুনগুলো আগে: কী দেখেছে, আপনার নীতি কী ঠিক করেছে আর কী হয়েছে। এটি শুধু নির্দিষ্ট নিয়ম থেকে প্রস্তাব করে, গ্রাহক কী লিখল তা থেকে কখনো নয়।',
    policies: 'নীতি',
    activity: 'খতিয়ান',
    approvals: 'অনুমোদন',
    filter: 'দেখান',
    all: 'সব',
    empty: 'এখনও কিছু নেই',
    emptyHelp: 'কোনো কাজ চালু করুন (মহড়া দিয়ে শুরু করা ভালো), তার প্রস্তাবগুলো এখানে দেখাবে।',
    flagOff: 'অটোপাইলট এখন বন্ধ: চালু না হওয়া পর্যন্ত কিছু প্রস্তাব করবে না।',
    wouldHave: (o: string) => `মহড়া: আসলে হলে ${o}`,
    amount: 'পরিমাণ',
    noAmount: 'পরিমাণ নেই',
    runsAt: (t: string) => `${t}-এ করবে`,
    replayed: 'থেমে যাওয়ার পর আবার চালানো হয়েছে: কাজটি আগেই হয়ে গিয়েছিল',
    attempts: (n: string) => `${n} বার চেষ্টা`,
    older: 'আগের',
    newest: 'নতুনগুলো',
    failed: 'খতিয়ান আনা যায়নি',
    rule: 'নিয়ম',
    shadow: 'মহড়া, গত সাত দিন',
    shadowHelp: 'কাজগুলো মহড়ায় থাকার সময় অটোপাইলট আসলে কী করত আর কত টাকার। এখানের কিছুই চালানো হয়নি।',
    shadowLine: (n: string, what: string, amount: string) => `${n} বার ${what}${amount ? `, ${amount}` : ''}`,
    shadowDays: (n: string) => `৭ দিনের মধ্যে ${n} দিন মহড়া`,
    shadowReady: 'নিজে করতে প্রস্তুত',
  },
}

export const STATUS_LABEL: Record<PilotLang, Record<PilotProposalStatus, string>> = {
  en: {
    queued: 'Waiting to run',
    executing: 'Running',
    executed: 'Done',
    failed: 'Failed',
    refused: 'Not done',
    awaiting_approval: 'Waiting for approval',
    suggested: 'Suggested',
    dry_run: 'Dry run',
    skipped: 'Skipped',
    rejected: 'Rejected',
    expired: 'Not answered in time',
  },
  bn: {
    queued: 'করার অপেক্ষায়',
    executing: 'চলছে',
    executed: 'হয়েছে',
    failed: 'ব্যর্থ',
    refused: 'করা হয়নি',
    awaiting_approval: 'অনুমোদনের অপেক্ষায়',
    suggested: 'পরামর্শ',
    dry_run: 'মহড়া',
    skipped: 'বাদ পড়েছে',
    rejected: 'বাতিল',
    expired: 'সময়মতো উত্তর আসেনি',
  },
}

/** What a dry run would have done ("it would have …"). */
export const OUTCOME_TEXT: Record<PilotLang, Record<string, string>> = {
  en: { act: 'done it', approve: 'asked for approval', suggest: 'suggested it', refused: 'not done it (a limit)' },
  bn: { act: 'নিজেই করত', approve: 'অনুমোদন চাইত', suggest: 'পরামর্শ দিত', refused: 'করত না (সীমা)' },
}

/** Why a proposal went the way it did, in the owner's words (the code otherwise). */
export const REASON_TEXT: Record<PilotLang, Record<string, string>> = {
  en: {
    amount_unknown: 'the amount is not known',
    currency_mismatch: 'another currency than the limits',
    over_amount_limit: 'above the limit per action',
    over_daily_count: "the day's number is reached",
    over_daily_amount: "above the day's amount",
    two_step_threshold: 'money out above the two-step amount',
    plan_without_act: 'your plan asks first',
    quiet_hours: 'quiet hours',
    workspace_ceiling: "held to the workspace's policy",
    no_longer_applies: 'no longer needed (it changed meanwhile)',
    policy_changed: 'the policy changed before it ran',
    outcome_unknown: 'interrupted: check whether it ran',
    execution_unavailable: 'could not be prepared in time: it did not run',
    rejected_by_approver: 'an approver rejected it',
    approval_expired: 'nobody approved it in time',
    action_paused: 'the action is paused after an unusual day',
    anomaly_single_amount: 'unusual: far above the largest amount approved',
    anomaly_day_count: 'unusual: far more than on a usual day',
    anomaly_day_amount: 'unusual: far more money than on a usual day',
  },
  bn: {
    amount_unknown: 'পরিমাণ জানা নেই',
    currency_mismatch: 'সীমার মুদ্রা আলাদা',
    over_amount_limit: 'প্রতিবারের সীমার বেশি',
    over_daily_count: 'দিনের সংখ্যা পূর্ণ',
    over_daily_amount: 'দিনের মোট সীমার বেশি',
    two_step_threshold: 'দুই ধাপের সীমার বেশি টাকা বাইরে',
    plan_without_act: 'আপনার প্ল্যানে আগে জিজ্ঞেস করে',
    quiet_hours: 'নীরব সময়',
    workspace_ceiling: 'ওয়ার্কস্পেসের নীতি অনুযায়ী',
    no_longer_applies: 'আর দরকার নেই (এর মধ্যে বদলে গেছে)',
    policy_changed: 'করার আগেই নীতি বদলেছে',
    outcome_unknown: 'মাঝপথে থেমেছে: হয়েছে কি না দেখে নিন',
    execution_unavailable: 'সময়মতো প্রস্তুত করা যায়নি: কাজটি হয়নি',
    rejected_by_approver: 'একজন অনুমোদনকারী বাতিল করেছেন',
    approval_expired: 'সময়মতো কেউ অনুমোদন করেননি',
    action_paused: 'অস্বাভাবিক দিনের পর কাজটি থামানো',
    anomaly_single_amount: 'অস্বাভাবিক: অনুমোদিত সবচেয়ে বড় পরিমাণের চেয়ে অনেক বেশি',
    anomaly_day_count: 'অস্বাভাবিক: সাধারণ দিনের চেয়ে অনেক বেশিবার',
    anomaly_day_amount: 'অস্বাভাবিক: সাধারণ দিনের চেয়ে অনেক বেশি টাকা',
  },
}

/** The Approvals page (C5): what waits for a person, the autopilot's and the two older queues'. */
export const APPROVALS = {
  en: {
    title: 'Approvals',
    description:
      'What the autopilot asks you before it acts, newest first. Approving runs exactly what is shown, through the same buttons your team uses; rejecting does nothing. Owners and admins also get each one by email and SMS with a link that works once.',
    show: 'Show',
    pending: 'Waiting for you',
    decided: 'Decided',
    all: 'Everything',
    empty: 'Nothing waits for you',
    emptyHelp: 'When an action is set to “Ask me first”, what the autopilot proposes waits here.',
    flagOff: 'The autopilot is switched off: nothing new will be asked until it is on.',
    approve: 'Approve',
    reject: 'Reject',
    reason: 'Why (optional, kept in the audit log)',
    confirmReject: 'Reject it',
    cancel: 'Cancel',
    approved: 'Approved: the autopilot does it now',
    rejectedToast: 'Rejected: nothing is done',
    failed: 'Not done',
    loadFailed: 'Could not load the approvals',
    expires: (t: string) => `Waits until ${t}`,
    decidedBy: (who: string, via: string) => (who ? `by ${who}${via}` : via.trim()),
    viaLink: ' from their link',
    viaExpiry: 'nobody answered in time',
    noAmount: 'No amount',
    twoStep: 'Two-step login',
    blocked: {
      decided: 'Already decided.',
      expired: 'Nobody answered in time: nothing was done.',
      person_required: 'Only a signed-in person approves.',
      permission_denied: 'You cannot decide this one: you do not have this permission yourself.',
      mfa_required: 'Money going out above the two-step amount: sign in with two-step login to approve it. You can still reject it.',
      different_approver: 'You set the policy behind this: another owner or admin approves money going out above the two-step amount. You can still reject it.',
    } as Record<string, string>,
    others: 'Also waiting for a person',
    othersHelp: 'These queues have their own pages; open one to decide.',
    shieldReview: 'Orders held for review',
    shieldReviewText: 'COD orders Shield could not settle by a call or an advance.',
    mcp: 'Assistant orders above your amount',
    mcpText: 'Orders an AI assistant created that wait for your confirmation.',
    lastUnit: 'Last-unit decisions',
    lastUnitText: 'Two channels sold the same last unit.',
    waiting: (n: string) => `${n} waiting`,
    nothing: 'Nothing waits',
    notLoaded: 'Not loaded',
  },
  bn: {
    title: 'অনুমোদন',
    description:
      'কাজ করার আগে অটোপাইলট যা জিজ্ঞেস করে, নতুনগুলো আগে। অনুমোদন দিলে ঠিক যা দেখানো আছে তা-ই হবে, আপনার দলের ব্যবহার করা একই বোতাম দিয়ে; বাতিল করলে কিছুই হবে না। মালিক ও অ্যাডমিনরা প্রতিটি ইমেইল ও SMS-এ একবার ব্যবহারযোগ্য লিঙ্কসহ পান।',
    show: 'দেখান',
    pending: 'আপনার অপেক্ষায়',
    decided: 'সিদ্ধান্ত হয়েছে',
    all: 'সব',
    empty: 'আপনার জন্য কিছু অপেক্ষায় নেই',
    emptyHelp: 'কোনো কাজ “আগে আমাকে জিজ্ঞেস করবে”-তে থাকলে অটোপাইলটের প্রস্তাব এখানে অপেক্ষা করবে।',
    flagOff: 'অটোপাইলট এখন বন্ধ: চালু না হওয়া পর্যন্ত নতুন কিছু জিজ্ঞেস করবে না।',
    approve: 'অনুমোদন',
    reject: 'বাতিল',
    reason: 'কেন (ঐচ্ছিক, অডিট লগে থাকবে)',
    confirmReject: 'বাতিল করুন',
    cancel: 'থাক',
    approved: 'অনুমোদিত: অটোপাইলট এখনই কাজটি করবে',
    rejectedToast: 'বাতিল: কিছুই করা হবে না',
    failed: 'হয়নি',
    loadFailed: 'অনুমোদনগুলো আনা যায়নি',
    expires: (t: string) => `${t} পর্যন্ত অপেক্ষা করবে`,
    decidedBy: (who: string, via: string) => (who ? `${who}${via}` : via.trim()),
    viaLink: ' (লিঙ্ক থেকে)',
    viaExpiry: 'সময়মতো কেউ উত্তর দেননি',
    noAmount: 'পরিমাণ নেই',
    twoStep: 'দুই ধাপের লগইন',
    blocked: {
      decided: 'সিদ্ধান্ত হয়ে গেছে।',
      expired: 'সময়মতো কেউ উত্তর দেননি: কিছুই করা হয়নি।',
      person_required: 'শুধু সাইন ইন করা একজন মানুষ অনুমোদন করতে পারেন।',
      permission_denied: 'আপনি এটির সিদ্ধান্ত নিতে পারবেন না: এই অনুমতি আপনার নিজেরই নেই।',
      mfa_required: 'দুই ধাপের সীমার বেশি টাকা বাইরে যাবে: অনুমোদন করতে দুই ধাপের লগইনে সাইন ইন করুন। বাতিল এখনই করা যায়।',
      different_approver: 'এর পেছনের নীতি আপনি ঠিক করেছেন: দুই ধাপের সীমার বেশি টাকা বাইরে গেলে অন্য মালিক বা অ্যাডমিন অনুমোদন করবেন। বাতিল এখনই করা যায়।',
    } as Record<string, string>,
    others: 'মানুষের অপেক্ষায় আরও যা আছে',
    othersHelp: 'এগুলোর নিজস্ব পাতা আছে; সিদ্ধান্ত নিতে খুলুন।',
    shieldReview: 'যাচাইয়ের জন্য আটকে থাকা অর্ডার',
    shieldReviewText: 'যে COD অর্ডার Shield কল বা অগ্রিম দিয়ে মেটাতে পারেনি।',
    mcp: 'আপনার সীমার বেশি সহকারীর অর্ডার',
    mcpText: 'AI সহকারীর তৈরি অর্ডার, যা আপনার নিশ্চিতকরণের অপেক্ষায়।',
    lastUnit: 'শেষ ইউনিটের সিদ্ধান্ত',
    lastUnitText: 'দুটি চ্যানেলে একই শেষ ইউনিট বিক্রি হয়েছে।',
    waiting: (n: string) => `${n}টি অপেক্ষায়`,
    nothing: 'কিছু অপেক্ষায় নেই',
    notLoaded: 'আনা যায়নি',
  },
}
