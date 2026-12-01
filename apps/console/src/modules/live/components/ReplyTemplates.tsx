import { useState } from 'react'
import { Info } from 'lucide-react'
import { Card, CardBody, CardHeader, TabList, Tabs, formatMoney, toBengaliDigits } from '@sola/ui'
import type { LiveFeatured } from '@sola/sdk/modules/live'

/**
 * The module's default reply wording (services/core/internal/modules/live/settings.go, settingsDefaults).
 * sola-core has no tenant endpoint to read or change the live settings (only sola ops can), so the console shows
 * the defaults as a reference and says so. Workspaces with custom wording see their own text in Messenger.
 */
const DEFAULT_TEMPLATES: Array<{ kind: string; label: string; when: string; bn: string; en: string }> = [
  {
    kind: 'claimed',
    label: 'Stock held',
    when: 'A claim locked stock. Sent with the private checkout link.',
    bn: '{name}, {product}{variant} × {qty} আপনার জন্য {minutes} মিনিট হোল্ড করা হলো ✅ মোট {total}। এই লিংকে অর্ডার কনফার্ম করুন ({expires} পর্যন্ত): {link}',
    en: 'Hi {name}! {product}{variant} × {qty} is locked for you for {minutes} minutes ✅ Total {total}. Confirm your order here before {expires}: {link}',
  },
  {
    kind: 'duplicate',
    label: 'Already held',
    when: 'The viewer already holds this product. The link is sent again.',
    bn: '{name}, {product}{variant} আগেই আপনার জন্য হোল্ড করা আছে। অর্ডার করুন: {link}',
    en: '{name}, {product}{variant} is already locked for you. Order here: {link}',
  },
  {
    kind: 'out_of_stock',
    label: 'Sold out',
    when: 'Not enough stock, or the product is not on sale now.',
    bn: 'দুঃখিত {name}, {product}{variant} এখন স্টকে নেই 😔',
    en: 'Sorry {name}, {product}{variant} is sold out right now 😔',
  },
  {
    kind: 'price',
    label: 'Price question',
    when: '"dam koto?", "price?": answered, never held.',
    bn: '{product}: {price}। কিনতে কমেন্ট করুন {code}',
    en: '{product}: {price}. Comment {code} to buy!',
  },
  {
    kind: 'needs_variant',
    label: 'Needs a size',
    when: 'The product has sizes or colours and the comment did not pick one.',
    bn: '{name}, {product} কোন সাইজ/কালার নেবেন? {options} — যেমন: {code} M',
    en: '{name}, which size/colour of {product}? {options} — e.g. {code} M',
  },
]

function render(template: string, values: Record<string, string>): string {
  return template.replace(/\{(\w+)\}/g, (m, k: string) => values[k] ?? m)
}

/** Read-only reference of what viewers receive, previewed with this session's first product. */
export function ReplyTemplates({ featured, ttlMinutes }: { featured: Pick<LiveFeatured, 'code' | 'name' | 'live_price_minor' | 'currency'>[]; ttlMinutes: number }) {
  const [lang, setLang] = useState<'bn' | 'en'>('bn')
  const f = featured[0]
  const price = f?.live_price_minor ? formatMoney(f.live_price_minor, { currency: f.currency, fraction: 'auto', numerals: lang === 'bn' ? 'beng' : 'latn' }) : lang === 'bn' ? '৳১,৪৫০' : '৳1,450'
  const total = f?.live_price_minor
    ? formatMoney(f.live_price_minor * 2, { currency: f.currency, fraction: 'auto', numerals: lang === 'bn' ? 'beng' : 'latn' })
    : lang === 'bn'
      ? '৳২,৯০০'
      : '৳2,900'
  const values: Record<string, string> = {
    name: lang === 'bn' ? 'রিনা' : 'Rina',
    product: f?.name ?? 'Fleece Hoodie',
    variant: ' (M)',
    qty: lang === 'bn' ? '২' : '2',
    minutes: lang === 'bn' ? toBengaliDigits(String(ttlMinutes)) : String(ttlMinutes),
    total,
    price,
    code: f?.code ?? 'A1',
    expires: lang === 'bn' ? 'রাত ৯:৪৫' : '9:45 pm',
    link: 'sola.link/c/…',
    options: 'S, M, L, XL',
  }
  return (
    <Card>
      <CardHeader
        title="Replies viewers receive"
        description="One private Messenger reply per comment, in Bangla or English to match the viewer."
        actions={
          <Tabs value={lang} onValueChange={(v) => setLang(v as 'bn' | 'en')}>
            <TabList aria-label="Reply language" items={[{ value: 'bn', label: 'বাংলা' }, { value: 'en', label: 'English' }]} />
          </Tabs>
        }
      />
      <CardBody className="flex flex-col gap-3">
        <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
          {DEFAULT_TEMPLATES.map((t) => (
            <li key={t.kind} className="flex flex-col gap-1 px-3 py-2.5 sm:flex-row sm:gap-4">
              <div className="shrink-0 sm:w-36">
                <p className="text-sm font-medium text-fg">{t.label}</p>
                <p className="text-xs text-fg-subtle">{t.when}</p>
              </div>
              <p lang={lang === 'bn' ? 'bn' : undefined} className={lang === 'bn' ? 'text-[14px] leading-[1.6] text-fg-muted' : 'text-sm text-fg-muted'}>
                {render(lang === 'bn' ? t.bn : t.en, values)}
              </p>
            </li>
          ))}
        </ul>
        <p className="flex items-start gap-2 text-xs text-fg-subtle">
          <Info className="mt-px size-3.5 shrink-0" aria-hidden="true" />
          These are the sola live defaults. Custom wording is a workspace setting that only the sola operations team can change today; the console
          cannot read or edit it yet.
        </p>
      </CardBody>
    </Card>
  )
}
