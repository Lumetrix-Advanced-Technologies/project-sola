import { Wordmark, type WordmarkProduct } from '@sola/ui'

/**
 * The sola wordmark, loaded after the page: the generated glyph table covers every product (≈17 KB), and the
 * mark only ever sits in the footer or behind a loading state, so it never delays the first paint.
 */
export default function BrandMark({ product = 'platform', size, className }: { product?: WordmarkProduct; size: number | 'sm'; className?: string }) {
  return <Wordmark product={product} size={size} className={className} />
}
