/**
 * Join class names, skipping falsy values. Intentionally tiny (no clsx / tailwind-merge): it sits on the checkout's
 * first load, whose JavaScript budget (100 KB gzipped) has no room for tailwind-merge.
 *
 * So it never resolves conflicts. A `className` given to a component lands NEXT to the component's own classes, and when
 * two utilities set the same property the one later in the generated CSS wins, whatever the order here (BUG-0270:
 * `hidden` on a Button or Badge loses to their `inline-flex`). To override a component's utility, use Tailwind's
 * important modifier (`px-0!`, `bg-product!`) or put the layout on a wrapper element (`<span className="hidden
 * sm:inline-flex"><Badge/></span>`). Inside the design system, give each state its own complete set of classes
 * instead of stacking a second colour on a base one.
 */
export function cn(...parts: Array<string | false | null | undefined | 0>): string {
  let out = ''
  for (const p of parts) if (p) out = out ? `${out} ${p}` : p
  return out
}
