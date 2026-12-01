/** Join class names, skipping falsy values. Intentionally tiny (no clsx / tailwind-merge). */
export function cn(...parts: Array<string | false | null | undefined | 0>): string {
  let out = ''
  for (const p of parts) if (p) out = out ? `${out} ${p}` : p
  return out
}
