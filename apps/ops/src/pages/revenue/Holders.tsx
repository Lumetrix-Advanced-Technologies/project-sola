import { useMemo } from "react";
import {
  type MRRRow,
  type RevenueFigures,
  type RevenueReport,
} from "@owletly/sdk/modules/ops";
import {
  Badge,
  Card,
  CardBody,
  Money,
  cn,
} from "@owletly/ui";
import { MonthlyColumns } from "../../components/MonthlyColumns";
import { SectionTitle } from "../../components/QueryState";
import { count, plural } from "../../lib/format";
import {
  ACCOUNTS,
  accountInfo,
  holderCards,
  holderInfo,
  isBangladeshRailCurrency,
  planLabel,
  type AccountFigures,
  type HolderCard,
  type HolderCurrencyGroup,
} from "../../lib/revenue";
import { Figure } from "./TotalBand";

export type Measure = "collected_minor" | "net_revenue_minor" | "invoiced_minor";
export const MEASURES: Array<{ value: Measure; label: string }> = [
  { value: "collected_minor", label: "Collected" },
  { value: "net_revenue_minor", label: "Net revenue" },
  { value: "invoiced_minor", label: "Invoiced" },
];

// ── holders ──────────────────────────────────────────────────────────────────────────────────

export function HolderCards({
  report,
  scopedAccount,
  measure,
  onMeasure,
}: {
  report: RevenueReport;
  scopedAccount: string;
  measure: Measure;
  onMeasure: (m: Measure) => void;
}) {
  // one card since ADR-0028 (Lumetrix); an account scope narrows the report the server sends, not the cards
  const cards = useMemo(() => holderCards(report), [report]);
  return (
    <section aria-labelledby="holders-h">
      <SectionTitle
        id="holders-h"
        description="Lumetrix’s revenue in each currency it bills in, with the settlement accounts that collected it. Currencies are never added together here; the converted total above is the management view."
        aside={
          <div
            role="group"
            aria-label="Chart shows"
            className="inline-flex rounded-md border border-line bg-surface p-0.5"
          >
            {MEASURES.map((m) => (
              <button
                key={m.value}
                type="button"
                aria-pressed={measure === m.value}
                onClick={() => onMeasure(m.value)}
                className={cn(
                  "rounded-[5px] px-2.5 py-1 text-xs font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus",
                  measure === m.value
                    ? "bg-inverse text-on-inverse"
                    : "text-fg-muted hover:text-fg",
                )}
              >
                {m.label}
              </button>
            ))}
          </div>
        }
      >
        Holder and settlement accounts
      </SectionTitle>
      <div className="grid gap-4 xl:grid-cols-2">
        {cards.map((c) => (
          <HolderCardView
            key={c.holder}
            card={c}
            measure={measure}
            reporting={report.total.currency}
            scopedAccount={scopedAccount}
          />
        ))}
      </div>
    </section>
  );
}

function HolderCardView({
  card,
  measure,
  reporting,
  scopedAccount,
}: {
  card: HolderCard;
  measure: Measure;
  reporting: string;
  scopedAccount: string;
}) {
  const info = holderInfo(card.holder);
  const accounts = card.accounts.map((a) => a.label);
  return (
    <Card className="flex min-w-0 flex-col">
      <div className="flex items-start justify-between gap-3 px-5 pb-3 pt-4">
        <div className="min-w-0">
          <h3 className="font-display text-[19px] font-medium text-fg">
            {card.title}
          </h3>
          <p className="mt-0.5 text-sm text-fg-muted">
            Owletly’s owner, seller of record and invoice issuer in every market. Holds the{" "}
            {accounts.length > 1
              ? `${accounts.slice(0, -1).join(", ")} and ${accounts.at(-1)} settlement accounts`
              : `${accounts[0] ?? ""} account`}
            {info.countryName ? `, ${info.countryName}` : ""}
          </p>
          <ul
            className="mt-2 flex flex-wrap gap-1.5"
            aria-label="Settlement accounts"
          >
            {card.accounts.map((a) => (
              <li
                key={a.account}
                className="inline-flex items-center gap-1.5 rounded-full border border-line px-2 py-0.5 text-xs text-fg-muted"
              >
                <span
                  className="size-2 rounded-[2px]"
                  style={{ background: ACCOUNTS[a.account]?.color }}
                  aria-hidden="true"
                />
                {a.title}
              </li>
            ))}
          </ul>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-1.5">
          <Badge
            tone="neutral"
            title="Country of the holder entity (the tax regime follows each rail, not the holder)"
          >
            {card.country}
          </Badge>
          {card.converted ? (
            <p className="text-right text-xs text-fg-subtle">
              <Money
                minor={card.converted.net_revenue_minor}
                currency={reporting}
                className="font-medium text-fg"
              />
              <span className="block">
                net, in {reporting}
                {card.converted.complete ? "" : " (incomplete)"}
              </span>
            </p>
          ) : null}
        </div>
      </div>
      <CardBody className="flex flex-col gap-6">
        {card.groups.length ? (
          card.groups.map((g) => (
            <CurrencyGroup
              key={g.currency}
              g={g}
              measure={measure}
              scopedAccount={scopedAccount}
            />
          ))
        ) : (
          <p className="text-sm text-fg-subtle">
            No invoices or subscriptions for {card.title} in the period.
          </p>
        )}
      </CardBody>
    </Card>
  );
}

function CurrencyGroup({
  g,
  measure,
  scopedAccount,
}: {
  g: HolderCurrencyGroup;
  measure: Measure;
  scopedAccount: string;
}) {
  const f = g.figures;
  const cur = g.currency;
  const measureLabel =
    MEASURES.find((m) => m.value === measure)?.label ?? "Collected";
  const byMonth = new Map(g.months.map((m) => [m.month, m.figures]));
  const accounts = scopedAccount
    ? g.accounts.filter((a) => a.account === scopedAccount)
    : g.accounts;
  const series = accounts.map((a) => ({
    key: a.account,
    label: accountInfo(a.account).label,
    color: accountInfo(a.account).color,
  }));
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-baseline justify-between gap-3">
        <p className="text-xs font-medium text-fg-subtle">In {cur}</p>
        <p className="text-xs text-fg-subtle">
          {plural(f.invoices, "invoice")}, {count(f.paid_invoices)} paid
          {f.refunds ? `, ${plural(f.refunds, "refund")}` : ""}
        </p>
      </div>
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3">
        <Figure
          label="Invoiced"
          minor={f.invoiced_minor}
          currency={cur}
          hint={
            f.invoiced_tax_minor ? (
              <>
                incl. tax <Money minor={f.invoiced_tax_minor} currency={cur} />
              </>
            ) : undefined
          }
        />
        <Figure label="Collected" minor={f.collected_minor} currency={cur} />
        <Figure
          label="Refunded"
          minor={f.refunded_minor}
          currency={cur}
          hint={
            f.refunded_tax_minor ? (
              <>
                tax <Money minor={f.refunded_tax_minor} currency={cur} />
              </>
            ) : undefined
          }
        />
        <Figure
          label="Outstanding"
          minor={f.outstanding_minor}
          currency={cur}
        />
        <Figure
          label="Tax collected"
          minor={f.tax_collected_minor}
          currency={cur}
          hint={
            f.vat_withheld_minor ? (
              <>
                withheld at source{" "}
                <Money minor={f.vat_withheld_minor} currency={cur} />
              </>
            ) : undefined
          }
        />
        <div className="-mx-2.5 -my-1.5 min-w-0 rounded-md bg-surface-2 px-2.5 py-1.5">
          <dt className="text-xs text-fg-muted">Net revenue</dt>
          <dd className="mt-0.5 truncate text-[15px] font-semibold text-fg">
            <Money minor={f.net_revenue_minor} currency={cur} />
            <span className="block text-xs font-normal text-fg-subtle">
              excluding tax
            </span>
          </dd>
        </div>
      </dl>
      {g.mrr ? <MrrLine m={g.mrr} /> : null}
      <AccountTable accounts={accounts} currency={cur} />
      {g.months.length ? (
        <MonthlyColumns
          points={g.months.map((m) => ({
            month: m.month,
            values: accounts.map((a) => m.accounts[a.account]?.[measure] ?? 0),
          }))}
          series={series}
          currency={cur}
          measure={measureLabel}
          details={(month) => (
            <MonthDetails f={byMonth.get(month)} currency={cur} />
          )}
        />
      ) : null}
      {g.plans.length ? <PlanTable plans={g.plans} currency={cur} /> : null}
    </div>
  );
}

/**
 * The holder's settlement accounts in this currency, one column each (they add up to the figures above). Transposed so
 * a half-width card never scrolls sideways: rows are the figures, columns the accounts.
 */
function AccountTable({
  accounts,
  currency,
}: {
  accounts: AccountFigures[];
  currency: string;
}) {
  if (!accounts.length) return null;
  const rows: Array<[string, (f: RevenueFigures) => number, boolean?]> = [
    ["Invoiced", (f) => f.invoiced_minor],
    ["Collected", (f) => f.collected_minor],
    ["Refunded", (f) => f.refunded_minor],
    ["Outstanding", (f) => f.outstanding_minor],
    ["Tax collected", (f) => f.tax_collected_minor],
    ["Net revenue", (f) => f.net_revenue_minor, true],
  ];
  return (
    <div className="overflow-x-auto rounded-md border border-line">
      <table className="w-full text-sm">
        <caption className="sr-only">
          Settlement accounts, in {currency}
        </caption>
        <thead className="bg-surface-2 text-xs">
          <tr>
            <th
              scope="col"
              className="px-3 py-1.5 text-left font-medium text-fg-subtle"
            >
              By account
            </th>
            {accounts.map((a) => (
              <th
                key={a.account}
                scope="col"
                className="px-3 py-1.5 text-right font-medium text-fg"
              >
                <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
                  <span
                    className="size-2 shrink-0 rounded-[2px]"
                    style={{ background: accountInfo(a.account).color }}
                    aria-hidden="true"
                  />
                  {a.title}
                </span>
                <span className="block font-normal text-fg-subtle">
                  {a.figures.invoices
                    ? plural(a.figures.invoices, "invoice")
                    : "no invoices yet"}
                </span>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(([label, get, strong]) => (
            <tr key={label} className="border-t border-line">
              <th
                scope="row"
                className={cn(
                  "px-3 py-1.5 text-left font-normal",
                  strong ? "text-fg" : "text-fg-muted",
                )}
              >
                {label}
              </th>
              {accounts.map((a) => (
                <td
                  key={a.account}
                  className={cn(
                    "px-3 py-1.5 text-right",
                    strong ? "font-medium text-fg" : "text-fg-muted",
                  )}
                >
                  <Money minor={get(a.figures)} currency={currency} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function MrrLine({ m }: { m: MRRRow }) {
  return (
    <div className="flex flex-wrap items-baseline gap-x-5 gap-y-1 border-y border-line py-2.5 text-sm">
      <span className="text-fg-muted">
        MRR{" "}
        <Money
          minor={m.mrr_minor}
          currency={m.currency}
          className="font-medium text-fg"
        />
        {m.mrr_net_minor !== m.mrr_minor ? (
          <span className="text-xs text-fg-subtle">
            {" "}
            (<Money minor={m.mrr_net_minor} currency={m.currency} /> excl. tax)
          </span>
        ) : null}
      </span>
      <span className="text-fg-muted">
        ARR{" "}
        <Money
          minor={m.arr_minor}
          currency={m.currency}
          className="font-medium text-fg"
        />
      </span>
      <span className="text-xs text-fg-subtle">
        {plural(m.subscriptions, "paying subscription")} now, holder-level
        {isBangladeshRailCurrency(m.currency)
          ? " (Bangladeshi payers choose bKash or Nagad at each payment)"
          : ""}
      </span>
    </div>
  );
}

function MonthDetails({
  f,
  currency,
}: {
  f: RevenueFigures | undefined;
  currency: string;
}) {
  if (!f) return null;
  const rows: Array<[string, number]> = [
    ["Invoiced", f.invoiced_minor],
    ["Collected", f.collected_minor],
    ["Tax collected", f.tax_collected_minor],
    ["Refunded", f.refunded_minor],
    ["Net revenue", f.net_revenue_minor],
  ];
  return (
    <dl className="grid grid-cols-[auto_auto] gap-x-3 tabular-nums">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="opacity-75">{k}</dt>
          <dd className="text-right">
            <Money minor={v} currency={currency} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

function PlanTable({
  plans,
  currency,
}: {
  plans: Array<{ plan: string; figures: RevenueFigures }>;
  currency: string;
}) {
  return (
    <div className="overflow-x-auto rounded-md border border-line">
      <table className="w-full min-w-[440px] text-sm">
        <caption className="sr-only">By plan, in {currency}</caption>
        <thead className="bg-surface-2 text-xs text-fg-subtle">
          <tr>
            <th scope="col" className="px-3 py-1.5 text-left font-medium">
              Plan
            </th>
            <th scope="col" className="px-3 py-1.5 text-right font-medium">
              Invoices
            </th>
            <th scope="col" className="px-3 py-1.5 text-right font-medium">
              Invoiced
            </th>
            <th scope="col" className="px-3 py-1.5 text-right font-medium">
              Collected
            </th>
            <th scope="col" className="px-3 py-1.5 text-right font-medium">
              Net revenue
            </th>
          </tr>
        </thead>
        <tbody>
          {plans.map(({ plan, figures: f }) => (
            <tr key={plan} className="border-t border-line">
              <th
                scope="row"
                className="px-3 py-1.5 text-left font-normal capitalize text-fg"
              >
                {planLabel(plan)}
              </th>
              <td className="px-3 py-1.5 text-right tabular-nums">
                {count(f.invoices)}
              </td>
              <td className="px-3 py-1.5 text-right">
                <Money minor={f.invoiced_minor} currency={currency} />
              </td>
              <td className="px-3 py-1.5 text-right">
                <Money minor={f.collected_minor} currency={currency} />
              </td>
              <td className="px-3 py-1.5 text-right font-medium">
                <Money minor={f.net_revenue_minor} currency={currency} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
