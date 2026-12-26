import { formatDateTime, formatMoney } from '@owletly/ui'
import { canvasRasterizer, kickBytes, receiptBytes } from '../lib/escpos'
import { usePosCopy } from '../lib/i18n'
import { type PosCopy } from '../lib/copyEn'
import { columnsFor, printerLink, printerSettings, sendToPrinter } from '../lib/printer'
import type { LocalReceipt } from '../lib/receipt'
import { rateLabel } from '../lib/pricing'

/**
 * The printable receipt (58 or 80 mm, the register's paper; D-1680: through the system print dialog). A VAT-registered
 * branch's receipt is a Mushak-6.3 VAT invoice (D-1689): the seller's name, address and BIN, the number and time, each
 * item with its quantity, price, VAT rate and VAT, the VAT split by rate and the total. "Owletly" appears only as the
 * register's optional footer (D-1081). Plain black on white in print, whatever the theme. Its labels follow the till's
 * language (lib/i18n.ts).
 *
 * A receipt composed offline is provisional: its number is the till's (`<code>-P<device>-00001`), which the sale keeps
 * when it is synced; the server's receipt of that sale prints its own number and the provisional one it replaces, so
 * both lead to the same sale in the books (GET /v1/pos/sales?number=).
 */
export function ReceiptView({ r, copy }: { r: LocalReceipt; copy?: PosCopy }) {
  const own = usePosCopy()
  const t = (copy ?? own).receipt
  const methods = (copy ?? own).method
  const m = (minor: number) => formatMoney(minor, { currency: r.currency })
  return (
    <div className="pos-receipt" data-width={r.widthMm} aria-label={t.label(r.number)} role="document">
      {r.header && <p className="pos-receipt-center whitespace-pre-line">{r.header}</p>}
      <p className="pos-receipt-center pos-receipt-strong">{r.seller.name}</p>
      {r.seller.branch && <p className="pos-receipt-center">{r.seller.branch}</p>}
      {r.seller.address.map((l) => (
        <p key={l} className="pos-receipt-center">
          {l}
        </p>
      ))}
      {r.seller.phone && (
        <p className="pos-receipt-center">
          {t.phone} {r.seller.phone}
        </p>
      )}
      {r.seller.bin && (
        <p className="pos-receipt-center">
          {t.bin} {r.seller.bin}
        </p>
      )}
      {r.seller.tradeLicence && (
        <p className="pos-receipt-center">
          {t.licence} {r.seller.tradeLicence}
        </p>
      )}
      <p className="pos-receipt-center pos-receipt-strong pos-receipt-gap">{r.mushak ? t.vatInvoice : t.cashMemo}</p>
      <dl className="pos-receipt-meta">
        <div>
          <dt>{r.provisional ? t.provisionalNo : t.no}</dt>
          <dd>{r.number}</dd>
        </div>
        {r.replaces && (
          <div>
            <dt>{t.provisionalNo}</dt>
            <dd>{r.replaces}</dd>
          </div>
        )}
        <div>
          <dt>{t.date}</dt>
          <dd>{formatDateTime(r.soldAt, 'datetime')}</dd>
        </div>
        <div>
          <dt>{t.till}</dt>
          <dd>{r.register}</dd>
        </div>
        {r.cashier && (
          <div>
            <dt>{t.cashier}</dt>
            <dd>{r.cashier}</dd>
          </div>
        )}
        {r.customer && (
          <div>
            <dt>{t.customer}</dt>
            <dd>{r.customer}</dd>
          </div>
        )}
      </dl>
      {r.provisional && <p className="pos-receipt-center pos-receipt-note">{t.provisional}</p>}
      {r.replaces && <p className="pos-receipt-center pos-receipt-note">{t.replaces(r.replaces)}</p>}
      <table className="pos-receipt-lines">
        <thead>
          <tr>
            <th scope="col">{t.item}</th>
            <th scope="col">{t.qty}</th>
            <th scope="col">{t.amount}</th>
          </tr>
        </thead>
        <tbody>
          {r.lines.map((l, i) => (
            <tr key={`${l.sku}-${i}`}>
              <td>
                <span className="pos-receipt-strong">{l.name}</span>
                <span className="pos-receipt-sub">
                  {l.sku} · {m(l.unitPriceMinor)}
                  {l.discountMinor > 0 && ` · ${t.less} ${m(l.discountMinor)}`}
                  {r.mushak && ` · ${t.vat} ${rateLabel(l.taxRateBp)} ${m(l.taxMinor)}`}
                </span>
              </td>
              <td>{l.qty}</td>
              <td>{m(l.amountMinor)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <dl className="pos-receipt-totals">
        <div>
          <dt>{t.items}</dt>
          <dd>{m(r.itemsTotalMinor)}</dd>
        </div>
        {r.discountMinor > 0 && (
          <div>
            <dt>{t.discount}</dt>
            <dd>−{m(r.discountMinor)}</dd>
          </div>
        )}
        <div>
          <dt>{r.vatInclusive ? t.vatIncluded : t.vat}</dt>
          <dd>{m(r.taxMinor)}</dd>
        </div>
        <div className="pos-receipt-strong pos-receipt-total">
          <dt>{t.total}</dt>
          <dd>{m(r.totalMinor)}</dd>
        </div>
      </dl>
      {r.mushak && r.taxes.length > 0 && (
        <table className="pos-receipt-vat" aria-label={t.vatByRate}>
          <thead>
            <tr>
              <th scope="col">{t.rate}</th>
              <th scope="col">{t.value}</th>
              <th scope="col">{t.vat}</th>
            </tr>
          </thead>
          <tbody>
            {r.taxes.map((t) => (
              <tr key={t.rateBp}>
                <td>{rateLabel(t.rateBp)}</td>
                <td>{m(t.baseMinor)}</td>
                <td>{m(t.taxMinor)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <dl className="pos-receipt-totals">
        {r.payments.map((p, i) => (
          <div key={i}>
            <dt>
              {methods[p.method] ?? p.method}
              {p.reference && (
                <span className="pos-receipt-sub">
                  {t.ref} {p.reference}
                </span>
              )}
            </dt>
            <dd>{m(p.amountMinor)}</dd>
          </div>
        ))}
        <div>
          <dt>{t.tendered}</dt>
          <dd>{m(r.tenderedMinor)}</dd>
        </div>
        <div>
          <dt>{t.change}</dt>
          <dd>{m(r.changeMinor)}</dd>
        </div>
      </dl>
      {r.footer && <p className="pos-receipt-center pos-receipt-gap whitespace-pre-line">{r.footer}</p>}
      {r.owletlyFooter && <p className="pos-receipt-center pos-receipt-note">Owletly</p>}
    </div>
  )
}

/**
 * Prints the receipt on the screen through the system print dialog (the till's ESC/POS printer, set to the roll's
 * width there: kb/runbooks/pos.md §4). Only the receipt prints; the page around it does not.
 */
export function printReceipt(win: Pick<Window, 'print' | 'addEventListener'> = window) {
  const root = document.documentElement
  root.classList.add('pos-printing')
  // Chrome on Android returns from print() before it renders the page: the class goes once printing is over
  win.addEventListener('afterprint', () => root.classList.remove('pos-printing'), { once: true })
  win.print()
}

/**
 * Prints a sale's receipt the way this till is set up (lib/printer.ts): on its connected ESC/POS printer (no dialog),
 * else, or when the printer does not answer, through the system print dialog. Returns how it went out.
 */
export async function printSale(r: LocalReceipt, copy: PosCopy, print: () => void = printReceipt): Promise<'printer' | 'dialog' | 'fallback'> {
  const s = printerSettings()
  if (s.kind === 'dialog' || !printerLink()) {
    print()
    return 'dialog'
  }
  if (await sendToPrinter(receiptBytes(r, copy, { columns: columnsFor(s, r.widthMm), rasterize: canvasRasterizer() }))) return 'printer'
  print()
  return 'fallback'
}

/** Opens the cash drawer through the printer after a cash sale, when the cashier turned it on (and one is connected). */
export async function kickAfterCashSale(): Promise<boolean> {
  if (!printerSettings().kick) return false
  return sendToPrinter(kickBytes())
}
