import { useMemo, useState, type ReactNode } from "react";
import { Link, useSearchParams } from "react-router";
import {
  ArrowLeftRight,
  CircleCheck,
  Download,
  Info,
  RefreshCw,
  TriangleAlert,
} from "lucide-react";
import {
  ops,
  opsKeys,
  type ConvertedRow,
  type MRRRow,
  type RevenueFigures,
  type RevenueParams,
  type RevenueReconciliation,
  type RevenueReport,
  type RevenueTaxRow,
  type SettlementAccount,
} from "@owletly/sdk/modules/ops";
import { useOwletlyClient, useOwletlyQuery } from "@owletly/sdk/react";
import {
  Badge,
  Button,
  buttonClass,
  Card,
  CardBody,
  DateTime,
  Field,
  IconButton,
  Input,
  Money,
  PageContainer,
  PageHeader,
  Select,
  Tooltip,
  cn,
  useToast,
} from "@owletly/ui";
import { MonthEndPanel } from "../components/MonthEndPanel";
import { TokenRevenueSection } from "../components/TokenRevenueSection";
import { tokenRevenueOf } from "../lib/tokens";
import { FxRatesPanel } from "../components/FxRatesPanel";
import { MonthlyColumns } from "../components/MonthlyColumns";
import {
  PageSkeleton,
  ProblemNotice,
  SectionTitle,
} from "../components/QueryState";
import { useCan } from "../lib/access";
import { count, plural } from "../lib/format";
import {
  ACCOUNTS,
  HOLDERS,
  HOLDER_ORDER,
  PERIOD_OPTIONS,
  REPORTING_CURRENCIES,
  accountInfo,
  accountTitle,
  csvFilename,
  customPeriod,
  downloadText,
  fxRateLine,
  holderCards,
  holderInfo,
  holderTitle,
  inclusiveEnd,
  isAccount,
  missingPairs,
  oldestRate,
  planLabel,
  presetPeriod,
  share,
  zeroFigures,
  type AccountFigures,
  type HolderCard,
  type HolderCurrencyGroup,
  type Period,
  type PeriodPreset,
} from "../lib/revenue";

type Measure = "collected_minor" | "net_revenue_minor" | "invoiced_minor";
const MEASURES: Array<{ value: Measure; label: string }> = [
  { value: "collected_minor", label: "Collected" },
  { value: "net_revenue_minor", label: "Net revenue" },
  { value: "invoiced_minor", label: "Invoiced" },
];

/** "" = everything; a holder entity id; or `account:<id>` for one settlement account. */
const SCOPES: Array<{ value: string; label: string }> = [
  { value: "", label: "All holders" },
  ...HOLDER_ORDER.flatMap((h) => [
    { value: h, label: `${HOLDERS[h].entity}, all accounts` },
    ...HOLDERS[h].accounts.map((a) => ({
      value: `account:${a}`,
      label: accountTitle(a),
    })),
  ]),
];

function scopeParams(scope: string): Pick<RevenueParams, "holder" | "account"> {
  if (scope.startsWith("account:")) {
    const a = scope.slice("account:".length);
    return isAccount(a) ? { account: a } : {};
  }
  return scope === "patihash" || scope === "lumetrix" ? { holder: scope } : {};
}

/** Period, reporting currency and chart measure live in the URL so a view can be shared with the founders. */
function useRevenueParams() {
  const [params, setParams] = useSearchParams();
  const preset = (
    PERIOD_OPTIONS.some((o) => o.value === params.get("period"))
      ? params.get("period")
      : "ytd"
  ) as PeriodPreset;
  const customFrom = params.get("from") ?? "";
  const customTo = params.get("to") ?? "";
  const period: Period = useMemo(() => {
    if (preset === "custom")
      return customPeriod(customFrom, customTo) ?? presetPeriod("ytd");
    return presetPeriod(preset);
  }, [preset, customFrom, customTo]);
  // founders P2-08 (D-1095): an AUD total by default
  const reporting = (params.get("currency") ?? "AUD").toUpperCase();
  const measure = (
    MEASURES.some((m) => m.value === params.get("measure"))
      ? params.get("measure")
      : "collected_minor"
  ) as Measure;
  const scope = SCOPES.some((o) => o.value === params.get("scope"))
    ? (params.get("scope") as string)
    : "";
  const update = (patch: Record<string, string | null>) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        for (const [k, v] of Object.entries(patch)) {
          if (v === null || v === "") n.delete(k);
          else n.set(k, v);
        }
        return n;
      },
      { replace: true },
    );
  return {
    preset,
    customFrom,
    customTo,
    period,
    reporting,
    measure,
    scope,
    update,
  };
}

/**
 * owletly's own subscription revenue (founders' request 2026-12-02): the total in a reporting currency, split by holder
 * entity — patiHash (bKash and Nagad merchant accounts) and Lumetrix (Stripe account) — and every figure per holder
 * and settlement account in its own currency, by plan and month.
 */
export function RevenuePage() {
  const can = useCan();
  const p = useRevenueParams();
  const client = useOwletlyClient();
  const { toast } = useToast();
  const [exporting, setExporting] = useState(false);
  const [fxOpen, setFxOpen] = useState(false);
  const [fxPrefill, setFxPrefill] = useState<{
    from: string;
    to: string;
  } | null>(null);
  const params: RevenueParams = {
    from: p.period.from,
    to: p.period.to,
    reporting_currency: p.reporting,
    ...scopeParams(p.scope),
  };
  const q = useOwletlyQuery(
    opsKeys.billingRevenue(params),
    (c, { signal }) => ops.billingRevenue(c, params, { signal }),
    {
      staleTime: 30_000,
      placeholderData: (prev) => prev,
    },
  );

  async function exportCsv() {
    setExporting(true);
    try {
      const text = await ops.billingRevenueCSV(client, params);
      downloadText(
        typeof text === "string" ? text : String(text ?? ""),
        csvFilename("revenue", p.period),
      );
    } catch (e) {
      toast({
        tone: "down",
        title: "Export failed",
        description:
          e instanceof Error ? e.message : "The CSV could not be built.",
      });
    } finally {
      setExporting(false);
    }
  }

  const addRate = (from: string, to: string) => {
    setFxPrefill({ from, to });
    setFxOpen(true);
    requestAnimationFrame(() =>
      document
        .getElementById("fx-rates")
        ?.scrollIntoView({ behavior: "smooth", block: "start" }),
    );
  };

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Revenue"
        description="What the Owletly team earns from subscriptions: a converted total, then each holder entity and the settlement accounts it holds."
        actions={
          <div className="flex items-center gap-2">
            {q.data ? (
              <span className="hidden text-xs text-fg-subtle sm:inline">
                Built <DateTime value={q.data.generated_at} format="relative" />
              </span>
            ) : null}
            <Tooltip content="Read the report again">
              <IconButton
                aria-label="Refresh report"
                loading={q.isFetching}
                onClick={() => void q.refetch()}
              >
                <RefreshCw />
              </IconButton>
            </Tooltip>
            <Button
              variant="secondary"
              icon={<Download />}
              loading={exporting}
              onClick={() => void exportCsv()}
              disabled={!can("ops.billing.read")}
            >
              Export CSV
            </Button>
            <Link
              to="/payments/contingency"
              className={buttonClass({ variant: "ghost", size: "md" })}
            >
              Bangladesh contingency
            </Link>
          </div>
        }
      >
        <Filters {...p} />
      </PageHeader>
      {q.isPending ? (
        <PageSkeleton tiles={4} />
      ) : q.isError && !q.data ? (
        <ProblemNotice
          error={q.error}
          onRetry={() => void q.refetch()}
          retrying={q.isFetching}
        />
      ) : q.data ? (
        <div
          className={cn(
            "flex flex-col gap-8 transition-opacity",
            q.isPlaceholderData && "opacity-60",
          )}
          aria-busy={q.isPlaceholderData}
        >
          <TotalBand
            report={q.data}
            onAddRate={addRate}
            scopedAccount={
              p.scope.startsWith("account:") ? p.scope.slice(8) : ""
            }
          />
          <HolderCards
            report={q.data}
            scope={p.scope}
            measure={p.measure}
            onMeasure={(m) =>
              p.update({ measure: m === "collected_minor" ? null : m })
            }
          />
          <TaxByRegime rows={q.data.tax_by_regime} />
          <TokenRevenueSection tokens={tokenRevenueOf(q.data)} />
          <MonthEndPanel />
          <FxRatesPanel
            reportingCurrency={q.data.reporting_currency}
            missing={q.data.total.missing_currencies}
            open={fxOpen}
            onOpenChange={setFxOpen}
            prefill={fxPrefill}
          />
          <Notes notes={q.data.notes} />
        </div>
      ) : null}
    </PageContainer>
  );
}

function Filters({
  preset,
  customFrom,
  customTo,
  period,
  reporting,
  scope,
  update,
}: ReturnType<typeof useRevenueParams>) {
  return (
    <div className="mt-4 flex flex-wrap items-end gap-3 pb-4">
      <Field label="Period" className="w-44">
        <Select
          size="sm"
          value={preset}
          onChange={(e) => {
            const v = e.target.value as PeriodPreset;
            if (v === "custom")
              update({
                period: "custom",
                from: period.from,
                to: inclusiveEnd(period.to),
              });
            else
              update({ period: v === "ytd" ? null : v, from: null, to: null });
          }}
          options={PERIOD_OPTIONS}
        />
      </Field>
      {preset === "custom" ? (
        <>
          <Field label="From" className="w-40">
            <Input
              size="sm"
              type="date"
              value={customFrom}
              onChange={(e) => update({ from: e.target.value })}
            />
          </Field>
          <Field label="To (inclusive)" className="w-40">
            <Input
              size="sm"
              type="date"
              value={customTo}
              min={customFrom}
              onChange={(e) => update({ to: e.target.value })}
            />
          </Field>
        </>
      ) : null}
      <Field label="Holder or account" className="w-56">
        <Select
          size="sm"
          value={scope}
          onChange={(e) => update({ scope: e.target.value || null })}
          options={SCOPES}
        />
      </Field>
      <Field label="Total in" className="w-28">
        <Select
          size="sm"
          value={reporting}
          onChange={(e) =>
            update({
              currency: e.target.value === "AUD" ? null : e.target.value,
            })
          }
          options={REPORTING_CURRENCIES.map((c) => ({ value: c, label: c }))}
        />
      </Field>
      <p className="pb-1.5 text-xs text-fg-subtle tabular-nums">
        {period.from} to {inclusiveEnd(period.to)} (each holder’s own days)
      </p>
    </div>
  );
}

// ── total ────────────────────────────────────────────────────────────────────────────────────

function TotalBand({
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
        content={`Accounts add up to their holders, holders to the total: ${plural(r.checked, "check")} passed.`}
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

function Figure({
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

// ── holders ──────────────────────────────────────────────────────────────────────────────────

function HolderCards({
  report,
  scope,
  measure,
  onMeasure,
}: {
  report: RevenueReport;
  scope: string;
  measure: Measure;
  onMeasure: (m: Measure) => void;
}) {
  const all = useMemo(() => holderCards(report), [report]);
  // a holder or account filter shows only that holder's card
  const scopedHolder = scope.startsWith("account:")
    ? accountInfo(scope.slice("account:".length)).holder
    : scope;
  const cards = scopedHolder
    ? all.filter((c) => c.holder === scopedHolder)
    : all;
  return (
    <section aria-labelledby="holders-h">
      <SectionTitle
        id="holders-h"
        description="Each holder entity in its own currency, with the settlement accounts it holds. The holders are different legal entities, so their amounts are never added together here."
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
        Holders and their accounts
      </SectionTitle>
      <div className="grid gap-4 xl:grid-cols-2">
        {cards.map((c) => (
          <HolderCardView
            key={c.holder}
            card={c}
            measure={measure}
            reporting={report.total.currency}
            scopedAccount={scope.startsWith("account:") ? scope.slice(8) : ""}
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
            Holds the{" "}
            {accounts.length > 1
              ? `${accounts.slice(0, -1).join(", ")} and ${accounts.at(-1)} merchant accounts`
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
            title="Country of the holder entity: selects the tax on its invoices"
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
        {HOLDERS[m.holder as "patihash"]?.accounts.length > 1
          ? " (payers choose the account at each payment)"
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

// ── tax and notes ────────────────────────────────────────────────────────────────────────────

const REGIME_LABEL: Record<string, string> = {
  BD_VAT: "Bangladesh VAT",
  AU_GST: "Australian GST",
  UNCONFIGURED: "No regime (no tax computed)",
  LEGACY: "Before tax was computed",
};

function TaxByRegime({ rows }: { rows: RevenueTaxRow[] }) {
  if (!rows.length) return null;
  return (
    <section aria-labelledby="tax-h">
      <SectionTitle
        id="tax-h"
        description="Output tax on Owletly’s invoices, per holder entity and regime, whichever of its accounts collected the money. Never netted across regimes: each entity owes its own."
      >
        Tax on Owletly’s invoices
      </SectionTitle>
      <div className="overflow-x-auto rounded-lg border border-line bg-surface">
        <table className="w-full min-w-[560px] text-sm">
          <thead className="bg-surface-2 text-xs text-fg-subtle">
            <tr>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Holder
              </th>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Regime
              </th>
              <th scope="col" className="px-4 py-2 text-right font-medium">
                Tax collected
              </th>
              <th scope="col" className="px-4 py-2 text-right font-medium">
                Withheld at source
              </th>
              <th scope="col" className="px-4 py-2 text-right font-medium">
                Tax refunded
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr
                key={`${r.holder}-${r.regime}-${r.currency}`}
                className="border-t border-line"
              >
                <th
                  scope="row"
                  className="px-4 py-2 text-left font-normal text-fg"
                >
                  {holderTitle(r.holder)}
                </th>
                <td className="px-4 py-2 text-fg-muted">
                  {REGIME_LABEL[r.regime] ?? r.regime}
                  {r.country ? (
                    <span className="ml-1.5 text-xs text-fg-subtle">
                      {r.country}
                    </span>
                  ) : null}
                </td>
                <td className="px-4 py-2 text-right">
                  <Money minor={r.tax_collected_minor} currency={r.currency} />
                </td>
                <td className="px-4 py-2 text-right">
                  <Money minor={r.vat_withheld_minor} currency={r.currency} />
                </td>
                <td className="px-4 py-2 text-right">
                  <Money minor={r.refunded_tax_minor} currency={r.currency} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function Notes({ notes }: { notes: string[] }) {
  if (!notes.length) return null;
  return (
    <section
      aria-labelledby="notes-h"
      className="rounded-lg border border-line px-5 py-4"
    >
      <h2
        id="notes-h"
        className="flex items-center gap-2 text-sm font-medium text-fg"
      >
        <Info className="size-4 text-fg-subtle" aria-hidden="true" />
        How these figures are counted
      </h2>
      <ul className="mt-2 flex max-w-[90ch] list-disc flex-col gap-1 pl-10 text-sm text-fg-muted marker:text-fg-faint">
        {notes.map((n) => (
          <li key={n}>{n}</li>
        ))}
      </ul>
    </section>
  );
}
