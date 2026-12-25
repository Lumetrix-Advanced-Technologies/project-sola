import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Phone } from 'lucide-react'
import { ProblemError, identity, identityKeys } from '@owletly/sdk'
import { notify, notifyKeys, type NotificationPreferences, type NotifyLocale, type PreferencesPatch } from '@owletly/sdk/modules/notify'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, Field, Input, PageContainer, PageHeader, Select, Skeleton, Switch, buttonClass, cn, safeStorage } from '@owletly/ui'

type Lang = 'en' | 'bn'

const LANG_KEY = 'owletly.settings.notifications.lang'

const COPY = {
  en: {
    title: 'Notifications',
    description: 'How Owletly reaches you in this workspace: which emails you get, the SMS alerts on your phone and when to stay quiet. These are your own choices; each person sets theirs.',
    back: 'Settings',
    lang: 'Language of this page',
    email: 'Email',
    emailHelp: 'Account mail (invitations, password and two-step login notices) always arrives.',
    alerts: 'Alerts',
    alertsHelp: 'Problems that need you: a channel that oversold, a sync that failed, the autopilot asking for an approval, its daily digest.',
    billing: 'Billing',
    billingHelp: 'Invoices, failed payments and a plan about to lapse.',
    privacy: 'Privacy requests',
    privacyHelp: "A marketplace's request to erase or export a shopper's data, and when it is done.",
    feedback: 'Your feedback',
    feedbackHelp: 'Updates on the reports you sent.',
    sms: 'SMS',
    smsHelp: 'Urgent alerts reach your phone only with a number verified here and SMS alerts on: the autopilot asks you to approve money out by SMS, and its live check before going live needs an owner reachable this way.',
    smsUnavailable: 'SMS is not available on this server yet, so alerts come by email only.',
    phone: 'Mobile number',
    phoneHelp: 'A Bangladeshi mobile (01XXXXXXXXX) or +<country><number>. We text a 6-digit code to prove it is yours.',
    sendCode: 'Text me a code',
    codeSent: (to: string) => `We texted a code to ${to}. It works for 10 minutes.`,
    codeSimulated: 'This is a test server: no real SMS left it.',
    code: '6-digit code',
    verify: 'Verify the number',
    verified: (n: string) => `Verified: ${n}`,
    remove: 'Remove the number',
    smsAlerts: 'SMS alerts',
    smsAlertsHelp: 'Alerts as a short text as well as the email.',
    smsBilling: 'Billing by SMS',
    smsNeedsPhone: 'Verify a number first.',
    quiet: 'Quiet hours',
    quietHelp: "Held until they end: every SMS, and alert and billing email when you choose. Times are in the workspace's zone; empty uses the workspace's 22:00 to 09:00.",
    quietOn: 'Keep quiet hours',
    quietStart: 'From',
    quietEnd: 'Until',
    quietEmail: 'Hold alert and billing email too',
    urgent: 'Let urgent alerts through',
    urgentHelp: 'An oversold item or an approval the autopilot waits for reaches you even in quiet hours.',
    saveQuiet: 'Save quiet hours',
    messages: 'Language of my messages',
    messagesWorkspace: "The workspace's language",
    saved: 'Saved',
    on: 'On',
    off: 'Off',
    failed: 'Something went wrong.',
  },
  bn: {
    title: 'নোটিফিকেশন',
    description: 'এই ওয়ার্কস্পেসে Owletly কীভাবে আপনার কাছে পৌঁছাবে: কোন ইমেইল পাবেন, ফোনে কোন SMS সতর্কতা আসবে, কখন চুপ থাকবে। এগুলো আপনার নিজের পছন্দ; প্রত্যেকে নিজেরটা ঠিক করেন।',
    back: 'সেটিংস',
    lang: 'এই পাতার ভাষা',
    email: 'ইমেইল',
    emailHelp: 'অ্যাকাউন্টের মেইল (আমন্ত্রণ, পাসওয়ার্ড ও দুই ধাপের লগইনের নোটিশ) সবসময় আসবে।',
    alerts: 'সতর্কতা',
    alertsHelp: 'যেসব সমস্যায় আপনাকে দরকার: কোনো চ্যানেলে বেশি বিক্রি, ব্যর্থ সিঙ্ক, অটোপাইলটের অনুমোদনের অনুরোধ, তার দৈনিক সারাংশ।',
    billing: 'বিলিং',
    billingHelp: 'ইনভয়েস, ব্যর্থ পেমেন্ট আর মেয়াদ শেষ হতে চলা প্ল্যান।',
    privacy: 'গোপনীয়তার অনুরোধ',
    privacyHelp: 'কোনো মার্কেটপ্লেসের ক্রেতার তথ্য মুছে ফেলা বা রপ্তানির অনুরোধ, আর কখন তা সম্পন্ন হলো।',
    feedback: 'আপনার মতামত',
    feedbackHelp: 'আপনার পাঠানো রিপোর্টের খবর।',
    sms: 'SMS',
    smsHelp: 'জরুরি সতর্কতা ফোনে আসে শুধু এখানে যাচাই করা নম্বর আর SMS সতর্কতা চালু থাকলে: টাকা বাইরে যাওয়ার অনুমোদন অটোপাইলট SMS-এ চায়, আর লাইভ হওয়ার আগের যাচাইয়ে একজন মালিককে এভাবে পাওয়া দরকার।',
    smsUnavailable: 'এই সার্ভারে এখনো SMS নেই, তাই সতর্কতা শুধু ইমেইলে আসবে।',
    phone: 'মোবাইল নম্বর',
    phoneHelp: 'বাংলাদেশি মোবাইল (01XXXXXXXXX) অথবা +<দেশ><নম্বর>। নম্বরটি আপনার কি না যাচাই করতে আমরা ৬ অঙ্কের একটি কোড পাঠাব।',
    sendCode: 'কোড পাঠান',
    codeSent: (to: string) => `${to}-এ একটি কোড পাঠানো হয়েছে। ১০ মিনিট কাজ করবে।`,
    codeSimulated: 'এটি পরীক্ষার সার্ভার: আসল কোনো SMS যায়নি।',
    code: '৬ অঙ্কের কোড',
    verify: 'নম্বর যাচাই করুন',
    verified: (n: string) => `যাচাই করা: ${n}`,
    remove: 'নম্বর সরান',
    smsAlerts: 'SMS সতর্কতা',
    smsAlertsHelp: 'ইমেইলের সাথে ছোট বার্তাতেও সতর্কতা।',
    smsBilling: 'SMS-এ বিলিং',
    smsNeedsPhone: 'আগে একটি নম্বর যাচাই করুন।',
    quiet: 'নীরব সময়',
    quietHelp: 'শেষ না হওয়া পর্যন্ত আটকে থাকবে: সব SMS, আর চাইলে সতর্কতা ও বিলিংয়ের ইমেইল। সময় ওয়ার্কস্পেসের টাইম জোনে; খালি রাখলে ওয়ার্কস্পেসের রাত ১০টা থেকে সকাল ৯টা।',
    quietOn: 'নীরব সময় মানুন',
    quietStart: 'শুরু',
    quietEnd: 'শেষ',
    quietEmail: 'সতর্কতা ও বিলিংয়ের ইমেইলও আটকে রাখুন',
    urgent: 'জরুরি সতর্কতা আসতে দিন',
    urgentHelp: 'বেশি বিক্রি হওয়া পণ্য বা অটোপাইলটের অপেক্ষায় থাকা অনুমোদন নীরব সময়েও পৌঁছাবে।',
    saveQuiet: 'নীরব সময় সংরক্ষণ',
    messages: 'আমার বার্তার ভাষা',
    messagesWorkspace: 'ওয়ার্কস্পেসের ভাষা',
    saved: 'সংরক্ষিত',
    on: 'চালু',
    off: 'বন্ধ',
    failed: 'কিছু একটা ভুল হয়েছে।',
  },
} as const

const PROBLEM: Record<Lang, Record<string, string>> = {
  en: {
    invalid_code: 'That code did not work. Use the newest code we texted.',
    no_pending_code: 'Ask for a new code first.',
    phone_not_verified: 'Verify a number first.',
    phone_opted_out: 'This number replied STOP. Reply START from it, then try again.',
    sms_not_available: 'We cannot text that country yet.',
    rate_limited: 'Too many tries. Wait a little and try again.',
    sms_paused: 'SMS is paused right now. Try again later.',
    sms_failed: 'The SMS could not be sent. Try again later.',
  },
  bn: {
    invalid_code: 'কোডটি কাজ করেনি। সবশেষে পাঠানো কোডটি দিন।',
    no_pending_code: 'আগে নতুন কোড চান।',
    phone_not_verified: 'আগে একটি নম্বর যাচাই করুন।',
    phone_opted_out: 'এই নম্বর থেকে STOP পাঠানো হয়েছে। সেখান থেকে START পাঠিয়ে আবার চেষ্টা করুন।',
    sms_not_available: 'ওই দেশে এখনো SMS পাঠানো যায় না।',
    rate_limited: 'অনেকবার চেষ্টা হয়েছে। একটু পরে আবার চেষ্টা করুন।',
    sms_paused: 'এই মুহূর্তে SMS বন্ধ আছে। পরে চেষ্টা করুন।',
    sms_failed: 'SMS পাঠানো যায়নি। পরে চেষ্টা করুন।',
  },
}

function problemText(e: unknown, lang: Lang): string {
  if (e instanceof ProblemError) return PROBLEM[lang][e.code] ?? (e.errors[0]?.message || e.detail || e.title)
  return COPY[lang].failed
}

function useLang(fallback: Lang): [Lang, (l: Lang) => void] {
  const [v, setV] = useState<Lang | null>(() => {
    const s = safeStorage.get(LANG_KEY)
    return s === 'bn' || s === 'en' ? s : null
  })
  return [
    v ?? fallback,
    (l) => {
      safeStorage.set(LANG_KEY, l)
      setV(l)
    },
  ]
}

/**
 * Settings → Notifications (BUG-1428; notify.md §preferences): the signed-in person's own notification choices in this
 * workspace — the email categories, a phone verified by a texted code with SMS alerts, quiet hours and the language of
 * their messages — in Bangla and English. The autopilot's urgent approval SMS and the live check
 * pilot.owner_phone_verified_for_money_out need exactly this: a verified number with SMS alerts on.
 */
export function Component() {
  const qc = useQueryClient()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { staleTime: 5 * 60_000 })
  const prefs = useOwletlyQuery(notifyKeys.preferences(), (c, { signal }) => notify.getPreferences(c, { signal }))
  const fallback: Lang = prefs.data?.locale === 'bn' || (!prefs.data?.locale && me.data?.tenant?.country === 'BD') ? 'bn' : 'en'
  const [lang, setLang] = useLang(fallback)
  const t = COPY[lang]
  const [saved, setSaved] = useState(false)
  const put = (p: NotificationPreferences) => {
    qc.setQueryData(notifyKeys.preferences(), p)
    setSaved(true)
  }
  const update = useOwletlyMutation((c, patch: PreferencesPatch) => notify.updatePreferences(c, patch), { onSuccess: put })
  const p = prefs.data

  return (
    <PageContainer width="narrow">
      <div lang={lang} className={cn(lang === 'bn' && 'font-bengali')}>
        <PageHeader
          title={t.title}
          description={t.description}
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <LangSwitch lang={lang} onChange={setLang} label={t.lang} />
              <Link to="/settings" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                <ArrowLeft aria-hidden="true" />
                {t.back}
              </Link>
            </div>
          }
        />
        {prefs.isPending ? (
          <Skeleton className="h-64 w-full" />
        ) : prefs.isError || !p ? (
          <p role="alert" className="text-sm text-down">
            {problemText(prefs.error, lang)}
          </p>
        ) : (
          <>
            {update.error ? (
              <p role="alert" className="mb-4 text-sm text-down">
                {problemText(update.error, lang)}
              </p>
            ) : saved ? (
              <p role="status" className="mb-4 text-sm text-fg-muted">
                {t.saved}
              </p>
            ) : null}
            <Card className="mb-6">
              <CardHeader title={t.email} description={t.emailHelp} />
              <CardBody className="flex flex-col gap-4">
                {(['alerts', 'billing', 'privacy', 'feedback'] as const).map((cat) => (
                  <Toggle
                    key={cat}
                    label={t[cat]}
                    help={t[`${cat}Help`]}
                    checked={p.email[cat]}
                    disabled={update.isPending}
                    onChange={(v) => update.mutate({ email: { [cat]: v } })}
                  />
                ))}
              </CardBody>
            </Card>
            <SmsCard lang={lang} prefs={p} onSaved={put} update={(patch) => update.mutate(patch)} pending={update.isPending} />
            <QuietCard key={`${p.quiet_hours.start}-${p.quiet_hours.end}`} lang={lang} prefs={p} update={(patch) => update.mutate(patch)} pending={update.isPending} />
            <Card className="mb-6">
              <CardBody>
                <Field label={t.messages}>
                  <Select
                    value={p.locale}
                    disabled={update.isPending}
                    onChange={(e) => update.mutate({ locale: e.target.value as NotifyLocale })}
                    options={[
                      { value: '', label: t.messagesWorkspace },
                      { value: 'bn', label: 'বাংলা' },
                      { value: 'en', label: 'English' },
                    ]}
                  />
                </Field>
              </CardBody>
            </Card>
          </>
        )}
      </div>
    </PageContainer>
  )
}

function Toggle({ label, help, checked, disabled, onChange }: { label: string; help?: string; checked: boolean; disabled?: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="min-w-0">
        <p className="text-sm font-medium text-fg">{label}</p>
        {help ? <p className="text-sm text-fg-muted">{help}</p> : null}
      </div>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label={label} />
    </div>
  )
}

function SmsCard({
  lang,
  prefs,
  onSaved,
  update,
  pending,
}: {
  lang: Lang
  prefs: NotificationPreferences
  onSaved: (p: NotificationPreferences) => void
  update: (patch: PreferencesPatch) => void
  pending: boolean
}) {
  const t = COPY[lang]
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const start = useOwletlyMutation((c, v: string) => notify.startPhoneVerification(c, v, lang))
  const verify = useOwletlyMutation((c, v: string) => notify.verifyPhone(c, v), {
    onSuccess: (p) => {
      setCode('')
      setPhone('')
      start.reset()
      onSaved(p)
    },
  })
  const remove = useOwletlyMutation((c) => notify.removePhone(c), { onSuccess: onSaved })
  const verified = Boolean(prefs.sms_phone)
  const waiting = start.data?.pending_phone ?? prefs.pending_phone
  const err = start.error ?? verify.error ?? remove.error
  return (
    <Card className="mb-6">
      <CardHeader
        title={t.sms}
        description={prefs.sms_available ? t.smsHelp : t.smsUnavailable}
        actions={prefs.sms_available ? <Badge tone={verified && prefs.sms.alerts ? 'ok' : 'neutral'}>{verified && prefs.sms.alerts ? t.on : t.off}</Badge> : null}
      />
      {prefs.sms_available ? (
        <CardBody className="flex flex-col gap-4">
          {verified ? (
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="flex items-center gap-2 text-sm text-fg">
                <Phone className="size-4 text-ok" aria-hidden="true" />
                {t.verified(prefs.sms_phone)}
              </p>
              <Button size="sm" variant="ghost" loading={remove.isPending} onClick={() => remove.mutate()}>
                {t.remove}
              </Button>
            </div>
          ) : (
            <form
              className="flex flex-col gap-3"
              onSubmit={(e) => {
                e.preventDefault()
                if (phone.trim()) start.mutate(phone.trim())
              }}
            >
              <Field label={t.phone} help={t.phoneHelp}>
                <Input type="tel" inputMode="tel" autoComplete="tel" value={phone} onChange={(e) => setPhone(e.target.value)} />
              </Field>
              <div>
                <Button type="submit" size="sm" variant="secondary" loading={start.isPending} disabled={!phone.trim()}>
                  {t.sendCode}
                </Button>
              </div>
            </form>
          )}
          {!verified && waiting ? (
            <form
              className="flex flex-col gap-3"
              onSubmit={(e) => {
                e.preventDefault()
                if (code.trim()) verify.mutate(code.trim())
              }}
            >
              <p role="status" className="text-sm text-fg-muted">
                {t.codeSent(waiting)}
                {start.data?.simulated ? ` ${t.codeSimulated}` : ''}
              </p>
              <Field label={t.code}>
                <Input inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
              </Field>
              <div>
                <Button type="submit" size="sm" variant="primary" loading={verify.isPending} disabled={code.length !== 6}>
                  {t.verify}
                </Button>
              </div>
            </form>
          ) : null}
          {err ? (
            <p role="alert" className="text-sm text-down">
              {problemText(err, lang)}
            </p>
          ) : null}
          <Toggle
            label={t.smsAlerts}
            help={verified ? t.smsAlertsHelp : t.smsNeedsPhone}
            checked={verified && prefs.sms.alerts}
            disabled={!verified || pending}
            onChange={(v) => update({ sms: { alerts: v } })}
          />
          <Toggle
            label={t.smsBilling}
            help={verified ? undefined : t.smsNeedsPhone}
            checked={verified && prefs.sms.billing}
            disabled={!verified || pending}
            onChange={(v) => update({ sms: { billing: v } })}
          />
        </CardBody>
      ) : null}
    </Card>
  )
}

function QuietCard({ lang, prefs, update, pending }: { lang: Lang; prefs: NotificationPreferences; update: (patch: PreferencesPatch) => void; pending: boolean }) {
  const t = COPY[lang]
  const q = prefs.quiet_hours
  const [start, setStart] = useState(q.start)
  const [end, setEnd] = useState(q.end)
  return (
    <Card className="mb-6">
      <CardHeader title={t.quiet} description={t.quietHelp} />
      <CardBody className="flex flex-col gap-4">
        <Toggle label={t.quietOn} checked={q.enabled} disabled={pending} onChange={(v) => update({ quiet_hours: { enabled: v } })} />
        {q.enabled ? (
          <>
            <form
              className="flex flex-wrap items-end gap-3"
              onSubmit={(e) => {
                e.preventDefault()
                update({ quiet_hours: { start, end } })
              }}
            >
              <Field label={t.quietStart}>
                <Input type="time" value={start} onChange={(e) => setStart(e.target.value)} />
              </Field>
              <Field label={t.quietEnd}>
                <Input type="time" value={end} onChange={(e) => setEnd(e.target.value)} />
              </Field>
              <Button type="submit" size="sm" variant="secondary" loading={pending} disabled={start === q.start && end === q.end}>
                {t.saveQuiet}
              </Button>
            </form>
            <Toggle label={t.quietEmail} checked={q.email} disabled={pending} onChange={(v) => update({ quiet_hours: { email: v } })} />
          </>
        ) : null}
        <Toggle label={t.urgent} help={t.urgentHelp} checked={prefs.urgent_bypass} disabled={pending} onChange={(v) => update({ urgent_bypass: v })} />
      </CardBody>
    </Card>
  )
}

/** Bangla / English for this page (the person's pick, kept in this browser). */
function LangSwitch({ lang, onChange, label }: { lang: Lang; onChange: (l: Lang) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex h-8.5 items-center rounded-full border border-line bg-surface p-0.5 shadow-xs">
      {(['bn', 'en'] as const).map((l) => (
        <button
          key={l}
          type="button"
          role="radio"
          aria-checked={lang === l}
          lang={l}
          onClick={() => onChange(l)}
          className={cn(
            'owl-press h-7 rounded-full px-3 text-sm outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
            l === 'bn' && 'font-bengali',
            lang === l ? 'bg-accent-soft font-medium text-fg' : 'text-fg-muted hover:text-fg',
          )}
        >
          {l === 'bn' ? 'বাংলা' : 'English'}
        </button>
      ))}
    </div>
  )
}
