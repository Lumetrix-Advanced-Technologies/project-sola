import { useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import {
  Download,
  Info,
  RefreshCw,
} from "lucide-react";
import {
  ops,
  opsKeys,
  type RevenueParams,
  type RevenueTaxRow,
} from "@owletly/sdk/modules/ops";
import { useOwletlyClient, useOwletlyQuery } from "@owletly/sdk/react";
import {
  Button,
  buttonClass,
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
import {
  PageSkeleton,
  ProblemNotice,
  SectionTitle,
} from "../components/QueryState";
import { useCan } from "../lib/access";
import {
  ACCOUNT_ORDER,
  PERIOD_OPTIONS,
  REPORTING_CURRENCIES,
  accountTitle,
  csvFilename,
  customPeriod,
  downloadText,
  holderTitle,
  inclusiveEnd,
  isAccount,
  presetPeriod,
  type Period,
  type PeriodPreset,
} from "../lib/revenue";
import { TotalBand } from "./revenue/TotalBand";
import { HolderCards, MEASURES, type Measure } from "./revenue/Holders";

/**
 * "" = every settlement account, or `account:<id>` for one. There is one holder (Lumetrix, ADR-0028), so the page
 * never sends a `holder` filter: "all accounts" is the whole report.
 */
const SCOPES: Array<{ value: string; label: string }> = [
  { value: "", label: "All accounts" },
  ...ACCOUNT_ORDER.map((a) => ({
    value: `account:${a}`,
    label: accountTitle(a),
  })),
];

function scopeParams(scope: string): Pick<RevenueParams, "account"> {
  if (!scope.startsWith("account:")) return {};
  const a = scope.slice("account:".length);
  return isAccount(a) ? { account: a } : {};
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
 * owletly's own subscription revenue (founders' request 2026-12-02; ADR-0028): the total in a reporting currency, then
 * the one holder — Lumetrix, which holds the bKash, Nagad and Stripe settlement accounts — with every figure per
 * currency and settlement account, by plan and month.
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
  const scope = scopeParams(p.scope);
  const scopedAccount = scope.account ?? "";
  const params: RevenueParams = {
    from: p.period.from,
    to: p.period.to,
    reporting_currency: p.reporting,
    ...scope,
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
        description="What the Owletly team earns from subscriptions: a converted total, then Lumetrix’s settlement accounts (bKash, Nagad, Stripe) in their own currencies."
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
            scopedAccount={scopedAccount}
          />
          <HolderCards
            report={q.data}
            scopedAccount={scopedAccount}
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
      <Field label="Scope" className="w-56">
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
        {period.from} to {inclusiveEnd(period.to)} (each rail’s own days)
      </p>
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
        description="Output tax on Owletly’s invoices, per regime (BD VAT on the Bangladesh rail, AU GST on the international one), whichever account collected the money. Never netted across regimes."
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
