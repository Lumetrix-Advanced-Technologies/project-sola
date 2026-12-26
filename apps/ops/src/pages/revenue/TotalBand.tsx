import { type ReactNode } from "react";
import {
  ArrowLeftRight,
  CircleCheck,
  TriangleAlert,
} from "lucide-react";
import {
  type ConvertedRow,
  type RevenueReconciliation,
  type RevenueReport,
  type SettlementAccount,
} from "@owletly/sdk/modules/ops";
import {
  Badge,
  Button,
  Money,
  Tooltip,
  cn,
} from "@owletly/ui";
import { plural } from "../../lib/format";
import {
  accountInfo,
  accountTitle,
  fxRateLine,
  holderInfo,
  holderTitle,
  inclusiveEnd,
  isAccount,
  missingPairs,
  oldestRate,
  share,
  zeroFigures,
} from "../../lib/revenue";

// ── total ────────────────────────────────────────────────────────────────────────────────────

export function TotalBand({
  report,
  onAddRate,
  scopedAccount,
}: {
  report: RevenueReport;
  onAddRate: (from: string, to: string) => void;
  scopedAccount: string;
}) {
  const t = report.total;
  const cur = t.currency;
  const oldest = oldestRate(t.rates);
  const missing = missingPairs(t.missing_currencies, cur);
  return (
    <section
      aria-labelledby="total-h"
      className="overflow-hidden rounded-xl border border-line bg-surface"
    >
      <div className="grid lg:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]">
        <div className="flex flex-col gap-5 p-5 sm:p-6">
          <div className="flex flex-wrap items-center gap-2">
            <h2
              id="total-h"
              className="font-display text-lg font-medium text-fg"
            >
              Total in {cur}
            </h2>
            <Badge tone="neutral">Management view</Badge>
            {!t.complete ? (
              <Badge tone="degraded" icon={<TriangleAlert />}>
                Incomplete
              </Badge>
            ) : null}
            <ReconciliationBadge r={report.reconciliation} />
          </div>
          <div>
            <p className="text-sm text-fg-muted">
              Net revenue, excluding VAT and GST
            </p>
            <p className="mt-1 font-display text-[40px] font-semibold leading-[44px] tracking-[-0.02em] text-fg">
              <Money
                minor={t.net_revenue_minor}
                currency={cur}
                tabular={false}
              />
            </p>
          </div>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3">
            <Figure label="Invoiced" minor={t.invoiced_minor} currency={cur} />
            <Figure
              label="Collected"
              minor={t.collected_minor}
              currency={cur}
            />
            <Figure label="Refunded" minor={t.refunded_minor} currency={cur} />
            <Figure
              label="Outstanding"
              minor={t.outstanding_minor}
              currency={cur}
            />
            <Figure
              label="Tax collected"
              minor={t.tax_collected_minor}
              currency={cur}
            />
            <Figure
              label="MRR"
              minor={t.mrr_minor}
              currency={cur}
              hint={
                <>
                  ARR <Money minor={t.arr_minor} currency={cur} compact />
                </>
              }
            />
          </dl>
          <p className="max-w-[72ch] text-xs leading-5 text-fg-subtle">
            {t.label}
          </p>
        </div>
        <div className="flex flex-col gap-3 border-t border-line bg-surface-2/60 p-5 sm:p-6 lg:border-l lg:border-t-0">
          <h3 className="flex items-center gap-2 text-sm font-medium text-fg">
            <ArrowLeftRight
              className="size-4 text-fg-subtle"
              aria-hidden="true"
            />
            Rates used
          </h3>
          {t.rates.length ? (
            <ul className="flex flex-col gap-2.5">
              {t.rates.map((r) => (
                <li key={`${r.from}-${r.to}`} className="text-sm">
                  <span className="font-mono text-[13px] text-fg">
                    {fxRateLine(r)}
                  </span>
                  <span className="block text-xs text-fg-subtle">
                    as of <span className="tabular-nums">{r.as_of}</span>,{" "}
                    {r.source}
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-sm text-fg-muted">
              No conversion was needed
              {t.missing_currencies.length ? " or possible" : ""}.
            </p>
          )}
          {oldest ? (
            <p className="text-xs text-fg-subtle">
              The total is only as current as its oldest rate (
              <span className="tabular-nums">{oldest.as_of}</span>). Each
              currency uses the latest rate dated on or before{" "}
              <span className="tabular-nums">
                {inclusiveEnd(report.to.slice(0, 10))}
              </span>
              .
            </p>
          ) : null}
          {missing.length ? (
            <div
              role="note"
              className="mt-1 flex flex-col gap-2 rounded-lg border border-degraded/30 bg-degraded/6 p-3 text-sm"
            >
              <p className="flex items-start gap-2 text-fg">
                <TriangleAlert
                  className="mt-0.5 size-4 shrink-0 text-degraded"
                  aria-hidden="true"
                />
                <span>
                  {t.missing_currencies.join(" and ")}{" "}
                  {t.missing_currencies.length === 1 ? "is" : "are"} left out of
                  this total: no rate to {cur} dated on or before{" "}
                  {inclusiveEnd(report.to.slice(0, 10))}. The holder cards below
                  still show every amount in its own currency.
                </span>
              </p>
              <div className="flex flex-wrap gap-2 pl-6">
                {missing.map((m) => (
                  <Button
                    key={m.from}
                    size="sm"
                    variant="secondary"
                    onClick={() => onAddRate(m.from, m.to)}
                  >
                    Add {m.from} to {m.to} rate
                  </Button>
                ))}
              </div>
            </div>
          ) : null}
        </div>
      </div>
      <HolderSplit total={t} scopedAccount={scopedAccount} />
    </section>
  );
}

function ReconciliationBadge({ r }: { r: RevenueReconciliation | undefined }) {
  if (!r) return null;
  if (r.balanced)
    return (
      <Tooltip
        content={`Accounts add up to the holder, the holder to the total: ${plural(r.checked, "check")} passed.`}
      >
        <span>
          <Badge tone="ok" icon={<CircleCheck />}>
            Reconciled
          </Badge>
        </span>
      </Tooltip>
    );
  return (
    <Tooltip
      content={
        r.mismatches.slice(0, 4).join("; ") || "The levels do not add up."
      }
    >
      <span>
        <Badge tone="down" icon={<TriangleAlert />}>
          {plural(r.mismatches.length, "mismatch", "mismatches")}: report it as
          a defect
        </Badge>
      </span>
    </Tooltip>
  );
}

/**
 * The converted total split by holder entity and settlement account (management view): the founders' "how much
 * came in through each account". Shares are of the converted net revenue; a row missing a rate says so.
 */
function HolderSplit({
  total: t,
  scopedAccount,
}: {
  total: RevenueReport["total"];
  scopedAccount: string;
}) {
  const holders = t.by_holder ?? [];
  if (!holders.length) return null;
  const cur = t.currency;
  // every account of a holder, zero-filled: an account exists (and is reported) before its first payment
  const accountsOf = (h: ConvertedRow) => {
    const rows = (t.by_account ?? []).filter((a) => a.holder === h.holder);
    const known = holderInfo(h.holder).accounts;
    const zero = (account: SettlementAccount): ConvertedRow => ({
      ...zeroFigures(),
      holder: h.holder,
      holder_entity: h.holder_entity,
      account,
      complete: true,
      missing_currencies: [],
      mrr_minor: 0,
      mrr_net_minor: 0,
      arr_minor: 0,
      arr_net_minor: 0,
    });
    const ids = [
      ...new Set([...known, ...rows.map((r) => r.account).filter(isAccount)]),
    ].filter((a) => !scopedAccount || a === scopedAccount);
    return ids.map((a) => rows.find((r) => r.account === a) ?? zero(a));
  };
  return (
    <div className="border-t border-line px-5 py-4 sm:px-6">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="text-sm font-medium text-fg">
          By holder and account, in {cur}
        </h3>
        <p className="text-xs text-fg-subtle">
          Share of the converted net revenue
        </p>
      </div>
      <div className="mt-3 overflow-x-auto">
        <table className="w-full min-w-[720px] text-sm">
          <caption className="sr-only">
            The total in {cur} per holder entity and settlement account
          </caption>
          <thead className="text-xs text-fg-subtle">
            <tr className="border-b border-line">
              <th scope="col" className="py-1.5 pr-3 text-left font-medium">
                Holder / account
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Invoiced
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Collected
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Refunded
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Outstanding
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Tax collected
              </th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">
                Net revenue
              </th>
              <th
                scope="col"
                className="w-36 py-1.5 pl-3 text-left font-medium"
              >
                Share
              </th>
            </tr>
          </thead>
          <tbody>
            {holders.map((h) => (
              <SplitRows
                key={h.holder}
                holder={h}
                accounts={accountsOf(h)}
                currency={cur}
                whole={t.net_revenue_minor}
              />
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function SplitRows({
  holder: h,
  accounts,
  currency,
  whole,
}: {
  holder: ConvertedRow;
  accounts: ConvertedRow[];
  currency: string;
  whole: number;
}) {
  const info = holderInfo(h.holder);
  const cells = (r: ConvertedRow, strong: boolean) => (
    <>
      {(
        [
          "invoiced_minor",
          "collected_minor",
          "refunded_minor",
          "outstanding_minor",
          "tax_collected_minor",
        ] as const
      ).map((k) => (
        <td
          key={k}
          className={cn(
            "px-3 py-1.5 text-right",
            strong ? "text-fg" : "text-fg-muted",
          )}
        >
          <Money minor={r[k]} currency={currency} />
        </td>
      ))}
      <td
        className={cn(
          "px-3 py-1.5 text-right",
          strong ? "font-semibold text-fg" : "text-fg",
        )}
      >
        <Money minor={r.net_revenue_minor} currency={currency} />
      </td>
    </>
  );
  return (
    <>
      <tr className="border-t border-line first:border-t-0">
        <th scope="row" className="py-2 pr-3 text-left font-medium text-fg">
          <span className="flex items-center gap-2">
            {holderTitle(h.holder, h.holder_entity)}
            <span className="text-xs font-normal text-fg-subtle">
              {info.country}
            </span>
            {!h.complete ? (
              <Tooltip
                content={`No ${h.missing_currencies.join(", ")} rate: left out`}
              >
                <TriangleAlert
                  className="size-3.5 text-degraded"
                  aria-label={`Incomplete: ${h.missing_currencies.join(", ")} has no rate`}
                />
              </Tooltip>
            ) : null}
          </span>
        </th>
        {cells(h, true)}
        <td className="py-2 pl-3">
          <ShareBar
            parts={accounts.map((a) => ({
              color: accountInfo(a.account).color,
              value: share(a.net_revenue_minor, whole),
            }))}
            label={share(h.net_revenue_minor, whole)}
          />
        </td>
      </tr>
      {accounts.map((a) => (
        <tr key={a.account} className="text-[13px]">
          <th
            scope="row"
            className="py-1 pl-4 pr-3 text-left font-normal text-fg-muted"
          >
            <span className="flex items-center gap-2">
              <span
                className="size-2 shrink-0 rounded-[2px]"
                style={{ background: accountInfo(a.account).color }}
                aria-hidden="true"
              />
              {accountTitle(a.account, a.holder_entity)}
              {!a.complete ? (
                <span className="text-xs text-degraded">
                  no {a.missing_currencies.join(", ")} rate
                </span>
              ) : null}
            </span>
          </th>
          {cells(a, false)}
          <td className="py-1 pl-3 text-xs tabular-nums text-fg-subtle">
            {pct(share(a.net_revenue_minor, whole))}
          </td>
        </tr>
      ))}
    </>
  );
}

const pct = (x: number) =>
  x > 0 && x < 0.001
    ? "<0.1%"
    : `${(x * 100).toFixed(x >= 0.1 || x === 0 ? 0 : 1)}%`;

/** A thin 100% track: each account's share in its colour (secondary encoding: the percentage beside it). */
function ShareBar({
  parts,
  label,
}: {
  parts: Array<{ color: string; value: number }>;
  label: number;
}) {
  return (
    <span className="flex items-center gap-2">
      <span
        className="flex h-1.5 w-20 overflow-hidden rounded-full bg-surface-2"
        aria-hidden="true"
      >
        {parts.map((p, i) =>
          p.value > 0 ? (
            <span
              key={i}
              className="h-full border-r-2 border-surface last:border-r-0"
              style={{ width: `${p.value * 100}%`, background: p.color }}
            />
          ) : null,
        )}
      </span>
      <span className="text-xs tabular-nums text-fg-muted">{pct(label)}</span>
    </span>
  );
}

export function Figure({
  label,
  minor,
  currency,
  hint,
}: {
  label: string;
  minor: number;
  currency: string;
  hint?: ReactNode;
}) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="mt-0.5 truncate text-[15px] font-medium text-fg">
        <Money minor={minor} currency={currency} />
        {hint ? (
          <span className="block text-xs font-normal text-fg-subtle">
            {hint}
          </span>
        ) : null}
      </dd>
    </div>
  );
}
