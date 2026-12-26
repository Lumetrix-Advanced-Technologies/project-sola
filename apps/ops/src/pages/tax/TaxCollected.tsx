import { useMemo, useState } from "react";
import { Download } from "lucide-react";
import { ops, opsKeys } from "@owletly/sdk/modules/ops";
import { useOwletlyClient, useOwletlyQuery } from "@owletly/sdk/react";
import {
  Button,
  Card,
  EmptyState,
  Field,
  Money,
  Select,
  Skeleton,
  cn,
  useToast,
} from "@owletly/ui";
import {
  ProblemNotice,
  SectionTitle,
} from "../../components/QueryState";
import { count, plural } from "../../lib/format";
import {
  PERIOD_OPTIONS,
  csvFilename,
  downloadText,
  holderTitle,
  inclusiveEnd,
  monthLabel,
  presetPeriod,
  type PeriodPreset,
} from "../../lib/revenue";
import {
  countryName,
  taxByCountryPeriod,
  taxTotals,
} from "../../lib/taxRegimes";

// ── tax collected ────────────────────────────────────────────────────────────────────────────

export function TaxCollected() {
  const client = useOwletlyClient();
  const { toast } = useToast();
  const [preset, setPreset] =
    useState<Exclude<PeriodPreset, "custom">>("last_12");
  const [country, setCountry] = useState("");
  const period = useMemo(() => presetPeriod(preset), [preset]);
  const params = {
    from: period.from,
    to: period.to,
    country: country || undefined,
  };
  const q = useOwletlyQuery(
    opsKeys.billingTaxSummary(params),
    (c, { signal }) => ops.billingTaxSummary(c, params, { signal }),
    {
      staleTime: 30_000,
      placeholderData: (p) => p,
    },
  );
  const rows = useMemo(() => taxByCountryPeriod(q.data?.rows ?? []), [q.data]);
  const totals = useMemo(() => taxTotals(rows), [rows]);
  const [exporting, setExporting] = useState(false);

  async function exportCsv() {
    setExporting(true);
    try {
      const text = await ops.billingTaxSummaryCSV(client, params);
      downloadText(
        typeof text === "string" ? text : String(text ?? ""),
        csvFilename("tax-summary", period),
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

  return (
    <section aria-labelledby="collected-h">
      <SectionTitle
        id="collected-h"
        description="VAT and GST on Owletly’s own invoices, per country and month. Filing support for the adviser, not a return."
        aside={
          <Button
            size="sm"
            variant="secondary"
            icon={<Download />}
            loading={exporting}
            onClick={() => void exportCsv()}
          >
            Export CSV
          </Button>
        }
      >
        Tax collected
      </SectionTitle>
      <div className="mb-4 flex flex-wrap items-end gap-3">
        <Field label="Period" className="w-44">
          <Select
            size="sm"
            value={preset}
            onChange={(e) =>
              setPreset(e.target.value as Exclude<PeriodPreset, "custom">)
            }
            options={PERIOD_OPTIONS.filter((o) => o.value !== "custom")}
          />
        </Field>
        <Field label="Country" className="w-40">
          <Select
            size="sm"
            value={country}
            onChange={(e) => setCountry(e.target.value)}
            options={[
              { value: "", label: "All" },
              { value: "BD", label: "Bangladesh" },
              { value: "AU", label: "Australia" },
            ]}
          />
        </Field>
        <p className="pb-1.5 text-xs text-fg-subtle tabular-nums">
          {period.from} to {inclusiveEnd(period.to)}
        </p>
      </div>
      {q.isPending ? (
        <Skeleton className="h-48 rounded-lg" />
      ) : q.isError && !q.data ? (
        <ProblemNotice
          error={q.error}
          onRetry={() => void q.refetch()}
          retrying={q.isFetching}
        />
      ) : q.data ? (
        <div
          className={cn(
            "flex flex-col gap-4 transition-opacity",
            q.isPlaceholderData && "opacity-60",
          )}
        >
          {totals.length ? (
            <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
              {totals.map((t) => (
                <div
                  key={`${t.country}-${t.currency}`}
                  className="rounded-lg border border-line bg-surface p-4"
                >
                  <p className="text-sm text-fg-muted">
                    {t.taxName || "Tax"} in {countryName(t.country)}
                  </p>
                  <p className="mt-1 text-2xl font-semibold tracking-[-0.01em] text-fg">
                    <Money
                      minor={t.net_tax_minor}
                      currency={t.currency}
                      tabular={false}
                    />
                  </p>
                  <p className="mt-1 text-xs text-fg-subtle">
                    net of credit notes and voids; output tax{" "}
                    <Money minor={t.tax_minor} currency={t.currency} />
                    {t.vat_withheld_minor ? (
                      <>
                        , withheld at source{" "}
                        <Money
                          minor={t.vat_withheld_minor}
                          currency={t.currency}
                        />
                      </>
                    ) : null}
                    {t.certificates_pending
                      ? `, ${plural(t.certificates_pending, "certificate")} pending`
                      : ""}
                  </p>
                </div>
              ))}
            </div>
          ) : null}
          {rows.length ? (
            <TaxRowsTable rows={rows} />
          ) : (
            <Card>
              <EmptyState
                size="sm"
                title="No taxed invoices in this period"
                description={
                  q.data.legacy_invoices
                    ? `${plural(q.data.legacy_invoices, "invoice")} in the period ${q.data.legacy_invoices === 1 ? "was" : "were"} issued before tax was computed and carry no tax.`
                    : "Invoices issued from now on carry VAT or GST of the issuing entity’s country."
                }
              />
            </Card>
          )}
          {rows.length && q.data.legacy_invoices ? (
            <p className="text-xs text-fg-subtle">
              Also {plural(q.data.legacy_invoices, "legacy invoice")} without
              tax (issued before tax was computed).
            </p>
          ) : null}
          {q.data.notes.length ? (
            <ul className="flex max-w-[90ch] list-disc flex-col gap-1 pl-5 text-xs text-fg-muted marker:text-fg-faint">
              {q.data.notes.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

function TaxRowsTable({
  rows,
}: {
  rows: ReturnType<typeof taxByCountryPeriod>;
}) {
  return (
    <div className="overflow-x-auto rounded-lg border border-line bg-surface">
      <table className="w-full min-w-[1020px] text-sm">
        <caption className="sr-only">Tax per country and month</caption>
        <thead className="bg-surface-2 text-xs text-fg-subtle">
          <tr>
            <th scope="col" className="px-4 py-2 text-left font-medium">
              Month
            </th>
            <th scope="col" className="px-4 py-2 text-left font-medium">
              Country
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Invoices
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Taxable value
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Output tax
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              On paid invoices
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Withheld
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Credit notes
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Voids
            </th>
            <th scope="col" className="px-4 py-2 text-right font-medium">
              Net tax
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr
              key={`${r.period}-${r.country}-${r.regime}-${r.currency}`}
              className="border-t border-line align-top"
            >
              <th
                scope="row"
                className="whitespace-nowrap px-4 py-2 text-left font-normal text-fg"
              >
                {monthLabel(r.period)}
              </th>
              <td className="px-4 py-2">
                <span className="text-fg">
                  {countryName(r.country)} {r.taxName}
                </span>
                <span className="block text-xs text-fg-subtle">
                  {r.codes.join(", ")};{" "}
                  {r.holders.map((h) => holderTitle(h)).join(", ")}
                </span>
                {!r.verified ? (
                  <span className="block text-xs text-degraded">
                    Not verified by an adviser
                  </span>
                ) : null}
              </td>
              <td className="px-4 py-2 text-right tabular-nums">
                {count(r.invoices)}
              </td>
              <td className="px-4 py-2 text-right">
                <Money minor={r.taxable_minor} currency={r.currency} />
              </td>
              <td className="px-4 py-2 text-right">
                <Money minor={r.tax_minor} currency={r.currency} />
              </td>
              <td className="px-4 py-2 text-right">
                <Money minor={r.tax_paid_minor} currency={r.currency} />
              </td>
              <td className="px-4 py-2 text-right">
                <Money minor={r.vat_withheld_minor} currency={r.currency} />
                {r.certificates_pending ? (
                  <span className="block text-xs text-degraded">
                    {plural(r.certificates_pending, "certificate")} pending
                  </span>
                ) : null}
              </td>
              <td className="px-4 py-2 text-right">
                {r.credit_notes ? (
                  <>
                    <Money
                      minor={-r.credit_note_tax_minor}
                      currency={r.currency}
                    />
                    <span className="block text-xs text-fg-subtle">
                      {plural(r.credit_notes, "note")}
                    </span>
                  </>
                ) : (
                  <span className="text-fg-faint">—</span>
                )}
              </td>
              <td className="px-4 py-2 text-right">
                {r.voids ? (
                  <>
                    {/* an invoice counted in an earlier month and voided in this one (BUG-0990) */}
                    <Money minor={-r.voided_tax_minor} currency={r.currency} />
                    <span className="block text-xs text-fg-subtle">
                      {plural(r.voids, "void")} of earlier invoices
                    </span>
                  </>
                ) : (
                  <span className="text-fg-faint">—</span>
                )}
              </td>
              <td className="px-4 py-2 text-right font-medium">
                <Money minor={r.net_tax_minor} currency={r.currency} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
