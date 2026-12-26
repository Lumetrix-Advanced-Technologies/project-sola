import { useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import {
  BadgeCheck,
  CircleAlert,
  ExternalLink,
  Lock,
  Scale,
} from "lucide-react";
import { ops, opsKeys, type SettingsView } from "@owletly/sdk/modules/ops";
import { useOwletlyMutation, useOwletlyQuery } from "@owletly/sdk/react";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  PageContainer,
  PageHeader,
  Skeleton,
  TabList,
  TabPanel,
  Tabs,
  Tooltip,
  buttonClass,
  cn,
  useToast,
} from "@owletly/ui";
import {
  PageSkeleton,
  ProblemNotice,
  SectionTitle,
} from "../components/QueryState";
import { TaxRateSchedule } from "../components/TaxRateSchedule";
import { NO_PERMISSION, useCan } from "../lib/access";
import { plural } from "../lib/format";
import {
  accountTitle,
  holderTitle,
} from "../lib/revenue";
import {
  CONFIDENCE_LABEL,
  TREATMENT_LABEL,
  bpsLabel,
  countryName,
  issuersFromBilling,
  overridesSchema,
  regimesFromSettings,
  type IssuerTax,
  type RegimeRateRow,
  type RegimeView,
} from "../lib/taxRegimes";
import { patchFromChanges } from "./module/SettingsTab";
import { SettingsPanel } from "../panels/SettingsPanel";
import { TaxCollected } from "./tax/TaxCollected";

const RESEARCH_DOC = "/kb/legal/tax-per-market.md";

/**
 * Tax per market (founders' request 2026-12-02): every country's regime, locked to that country; the operator
 * overrides that change a rate; how owletly's own two entities tax their invoices; and the tax collected per
 * country and month. Not tax advice: every rate shows its source and whether an adviser verified it.
 */
export function TaxPage() {
  const books = useOwletlyQuery(opsKeys.settings("books", null), (c, { signal }) =>
    ops.getSettings(c, "books", null, { signal }),
  );
  const billing = useOwletlyQuery(
    opsKeys.settings("billing", null),
    (c, { signal }) => ops.getSettings(c, "billing", null, { signal }),
  );
  const regimes = useMemo(() => regimesFromSettings(books.data), [books.data]);
  const issuers = useMemo(
    () => issuersFromBilling(billing.data?.effective),
    [billing.data],
  );
  const [params, setParams] = useSearchParams();
  const countries = regimes.map((r) => r.country);
  const tabRaw = params.get("country") ?? "";
  const tab =
    countries.includes(tabRaw) || tabRaw === "other"
      ? tabRaw
      : (countries[0] ?? "other");

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Tax"
        description="Each market’s VAT or GST, locked to its country. A workspace uses only its own country’s regime, whatever its currency or payment rail."
        meta={
          <p className="flex items-start gap-2 text-sm text-fg-muted">
            <Scale
              className="mt-0.5 size-4 shrink-0 text-fg-subtle"
              aria-hidden="true"
            />
            <span>
              Research, not tax advice. Rates and rules stay unverified until a
              tax adviser in that country signs them off.{" "}
              <Link
                to={RESEARCH_DOC}
                className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
              >
                Sources and open questions
              </Link>
            </span>
          </p>
        }
      />
      <div className="flex flex-col gap-10">
        <section aria-labelledby="issuers-h">
          <SectionTitle
            id="issuers-h"
            description="Who issues Owletly’s own subscription invoices and which regime applies to them. Edited in billing settings."
            aside={
              <Link
                to="/modules/billing?tab=settings"
                className={buttonClass({ variant: "link", size: "sm" })}
              >
                Billing settings
              </Link>
            }
          >
            Owletly’s invoicing entities
          </SectionTitle>
          {billing.isPending ? (
            <Skeleton className="h-40 rounded-lg" />
          ) : billing.isError ? (
            <ProblemNotice
              error={billing.error}
              onRetry={() => void billing.refetch()}
              retrying={billing.isFetching}
            />
          ) : (
            <div className="grid gap-4 lg:grid-cols-2">
              {issuers.map((i) => (
                <IssuerCard
                  key={i.rail}
                  issuer={i}
                  regime={regimes.find((r) => r.country === i.country)}
                />
              ))}
            </div>
          )}
        </section>

        <section aria-labelledby="regimes-h">
          <SectionTitle
            id="regimes-h"
            description="The codes each country’s workspaces may use. Merchants pick among them; only operators change a rate, here, with a source."
          >
            Regimes
          </SectionTitle>
          {books.isPending ? (
            <PageSkeleton tiles={0} />
          ) : books.isError ? (
            <ProblemNotice
              error={books.error}
              onRetry={() => void books.refetch()}
              retrying={books.isFetching}
            />
          ) : (
            <Tabs
              value={tab}
              onValueChange={(v) =>
                setParams(
                  (p) => {
                    const n = new URLSearchParams(p);
                    n.set("country", v);
                    return n;
                  },
                  { replace: true },
                )
              }
            >
              <TabList
                aria-label="Countries"
                items={[
                  ...regimes.map((r) => ({
                    value: r.country,
                    label: `${countryName(r.country)} (${r.code})`,
                    count: r.rates.length,
                  })),
                  { value: "other", label: "Every other country" },
                ]}
              />
              {regimes.map((r) => (
                <TabPanel key={r.country} value={r.country} className="pt-4">
                  <RegimePanel regime={r} />
                </TabPanel>
              ))}
              <TabPanel value="other" className="pt-4">
                <UnconfiguredPanel countries={countries} />
              </TabPanel>
            </Tabs>
          )}
        </section>

        {books.data ? <OverridesSection view={books.data} /> : null}

        <TaxRateSchedule />

        <TaxCollected />
      </div>
    </PageContainer>
  );
}

// ── issuers ──────────────────────────────────────────────────────────────────────────────────

function IssuerCard({
  issuer: i,
  regime,
}: {
  issuer: IssuerTax;
  regime: RegimeView | undefined;
}) {
  const idLabel =
    i.country === "BD" ? "BIN" : i.country === "AU" ? "ABN" : "Tax ID";
  const rule = i.rule;
  return (
    <Card>
      <CardHeader
        title={`${holderTitle(i.holder, i.name)} · ${i.country === "BD" ? "Bangladesh rail" : "International rail"}`}
        description={`Settled by ${i.accounts.map((a) => accountTitle(a, i.name)).join(", ")}. Lumetrix issues the tax invoices for every payment into them (ADR-0028).`}
        actions={<CountryLock country={i.country} />}
      />
      <CardBody className="flex flex-col gap-4">
        <dl className="grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
          <div>
            <dt className="text-xs text-fg-subtle">Regime</dt>
            <dd className="mt-0.5 text-fg">
              {regime
                ? `${regime.code}, ${countryName(i.country)}`
                : i.country
                  ? `None for ${i.country}: no tax`
                  : "—"}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">{idLabel}</dt>
            <dd className="mt-0.5">
              {i.registrationId ? (
                <span className="font-mono text-[13px] text-fg">
                  {i.registrationId}
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 text-degraded">
                  <CircleAlert className="size-3.5" aria-hidden="true" />
                  Not entered
                </span>
              )}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">Registered for tax</dt>
            <dd className="mt-0.5 text-fg">
              {i.taxRegistered
                ? "Yes: invoices carry tax"
                : "No: plain invoices, no tax"}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">Customers at home</dt>
            <dd className="mt-0.5 font-mono text-[13px] text-fg">
              {rule?.domestic_code || "—"}
            </dd>
          </div>
          {i.country === "BD" ? (
            <div className="col-span-2">
              <dt className="text-xs text-fg-subtle">Customers abroad</dt>
              <dd className="mt-0.5 text-fg">
                Refused: the Bangladesh rail bills Bangladeshi workspaces only
                (bKash or Nagad, the payer’s choice).
              </dd>
            </div>
          ) : (
            <div className="col-span-2">
              <dt className="text-xs text-fg-subtle">Customers abroad</dt>
              <dd className="mt-0.5 text-fg">
                <span className="font-mono text-[13px]">
                  {rule?.foreign_code || "—"}
                </span>{" "}
                for a declared business with no local establishment, otherwise{" "}
                <span className="font-mono text-[13px]">
                  {rule?.foreign_fallback_code || "—"}
                </span>
                . Bangladeshi workspaces are refused.
              </dd>
            </div>
          )}
          {rule?.withholding_at_source ? (
            <div className="col-span-2">
              <dt className="text-xs text-fg-subtle">VAT deducted at source</dt>
              <dd className="mt-0.5 text-fg">
                Withholding customers pay net of VAT and send a Mushak-6.6
                certificate.
              </dd>
            </div>
          ) : null}
        </dl>
        <div className="flex flex-wrap items-center gap-2">
          <AdviserBadge verified={Boolean(rule?.verified_by_adviser)} />
          {rule?.decision_required ? (
            <Badge tone="degraded">Founders’ decision pending</Badge>
          ) : null}
        </div>
        {rule?.note ? (
          <p className="max-w-[80ch] text-xs leading-5 text-fg-muted">
            {rule.note}
          </p>
        ) : null}
      </CardBody>
    </Card>
  );
}

function CountryLock({ country }: { country: string }) {
  return (
    <Tooltip
      content={`Only ${countryName(country)}’s regime can apply. Another country’s code is refused at every layer.`}
    >
      <Badge tone="neutral" icon={<Lock />} tabIndex={0}>
        Locked to {country || "—"}
      </Badge>
    </Tooltip>
  );
}

function AdviserBadge({ verified }: { verified: boolean }) {
  return verified ? (
    <Badge tone="ok" icon={<BadgeCheck />}>
      Verified by an adviser
    </Badge>
  ) : (
    <Badge tone="degraded" icon={<CircleAlert />}>
      Not verified by an adviser
    </Badge>
  );
}

// ── regimes ──────────────────────────────────────────────────────────────────────────────────

function RegimePanel({ regime: r }: { regime: RegimeView }) {
  const overridden = r.rates.filter((x) => x.overridden).length;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <CountryLock country={r.country} />
        <p className="text-sm text-fg-muted">
          Only workspaces in {countryName(r.country)} use these{" "}
          {plural(r.rates.length, "code")}. No other country can add or post one
          of them.
        </p>
        {overridden ? (
          <Badge tone="accent">{plural(overridden, "operator override")}</Badge>
        ) : null}
      </div>
      <div className="overflow-x-auto rounded-lg border border-line bg-surface">
        <table className="w-full min-w-[880px] text-sm">
          <caption className="sr-only">
            {r.code} rate codes with sources
          </caption>
          <thead className="bg-surface-2 text-xs text-fg-subtle">
            <tr>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Code
              </th>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Treatment
              </th>
              <th scope="col" className="px-4 py-2 text-right font-medium">
                Rate now
              </th>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Source
              </th>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Verified
              </th>
              <th scope="col" className="px-4 py-2 text-left font-medium">
                Confidence
              </th>
            </tr>
          </thead>
          <tbody>
            {r.rates.map((x) => (
              <RateRow key={x.code} x={x} />
            ))}
          </tbody>
        </table>
      </div>
      <p className="text-xs text-fg-subtle">
        Built-in rates come from the research of 2026-12-02; their sources,
        dates and confidence are listed per code in{" "}
        <Link
          to={RESEARCH_DOC}
          className="underline decoration-line-strong underline-offset-4 hover:text-fg"
        >
          tax per market
        </Link>
        . An override shows its own.
      </p>
    </div>
  );
}

function RateRow({ x }: { x: RegimeRateRow }) {
  const conf = x.confidence ? CONFIDENCE_LABEL[x.confidence] : undefined;
  const changed = x.overridden && x.rateBps !== x.builtinBps;
  const pending = x.overridden && x.effectiveFrom && x.rateBps === x.builtinBps;
  return (
    <tr className="border-t border-line align-top">
      <th scope="row" className="px-4 py-2.5 text-left font-normal">
        <span className="font-mono text-[13px] font-medium text-fg">
          {x.code}
        </span>
        <span className="block text-xs text-fg-muted">{x.name}</span>
      </th>
      <td className="px-4 py-2.5 text-fg-muted">
        {TREATMENT_LABEL[x.treatment] ?? (x.treatment || "—")}
      </td>
      <td className="px-4 py-2.5 text-right tabular-nums">
        <span
          className={cn(
            "font-medium",
            changed ? "text-accent-strong" : "text-fg",
          )}
        >
          {bpsLabel(x.rateBps)}
        </span>
        {changed ? (
          <span className="block text-xs text-fg-subtle">
            built-in {bpsLabel(x.builtinBps)}
          </span>
        ) : null}
        {pending ? (
          <span className="block text-xs text-fg-subtle">
            from {x.effectiveFrom}
          </span>
        ) : null}
        {x.overridden && !changed && !pending && x.effectiveFrom ? (
          <span className="block text-xs text-fg-subtle">
            since {x.effectiveFrom}
          </span>
        ) : null}
      </td>
      <td className="max-w-[320px] px-4 py-2.5">
        {x.provenance === "override" ? (
          <>
            {x.sourceUrl ? (
              <a
                href={x.sourceUrl}
                target="_blank"
                rel="noreferrer noopener"
                className="inline-flex items-center gap-1 break-all text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
              >
                {hostOf(x.sourceUrl)}
                <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
              </a>
            ) : null}
            {x.sourceRef ? (
              <span className="block text-xs text-fg-muted">{x.sourceRef}</span>
            ) : null}
            {x.note ? (
              <span className="block text-xs text-fg-subtle">{x.note}</span>
            ) : null}
            {!x.sourceUrl && !x.sourceRef ? (
              <span className="text-xs text-fg-subtle">
                Operator override without a source
              </span>
            ) : null}
          </>
        ) : (
          <span className="text-xs text-fg-subtle">Built-in research</span>
        )}
      </td>
      <td className="whitespace-nowrap px-4 py-2.5 tabular-nums">
        {x.verifiedAt ? (
          <span className="text-fg">{x.verifiedAt}</span>
        ) : (
          <span className="text-xs text-fg-subtle">
            {x.provenance === "schema" ? "2026-12-02 (research)" : "—"}
          </span>
        )}
        <span className="mt-1 block">
          {x.verifiedByAdviser ? (
            <span className="inline-flex items-center gap-1 text-xs text-ok">
              <BadgeCheck className="size-3.5" aria-hidden="true" />
              Adviser
            </span>
          ) : (
            <span className="text-xs text-fg-subtle">No adviser yet</span>
          )}
        </span>
      </td>
      <td className="px-4 py-2.5">
        {conf ? (
          <Badge tone={conf.tone}>{conf.label}</Badge>
        ) : (
          <span className="text-xs text-fg-subtle">See research</span>
        )}
      </td>
    </tr>
  );
}

function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

function UnconfiguredPanel({ countries }: { countries: string[] }) {
  return (
    <Card>
      <EmptyState
        size="sm"
        icon={<Lock />}
        title="No tax is computed outside these countries"
        description={
          <>
            A workspace outside{" "}
            {countries.map(countryName).join(" and ") ||
              "the configured countries"}{" "}
            has no regime: books, sales and checkout add no VAT or GST,
            documents are plain invoices with a “No tax has been calculated”
            footer, and no other country’s rate is ever borrowed. Adding a
            market means adding its regime to the tax engine with sources, then
            an adviser’s sign-off.
          </>
        }
      />
    </Card>
  );
}

// ── operator overrides (the generic settings panel, narrowed to tax_rate_overrides) ─────────

function OverridesSection({ view }: { view: SettingsView }) {
  const can = useCan();
  const canWrite = can("ops.settings.write");
  const qc = useQueryClient();
  const { toast } = useToast();
  const schema = useMemo(() => overridesSchema(view), [view]);
  const save = useOwletlyMutation(
    (c, input: { values: Record<string, unknown>; reason: string }) =>
      ops.patchSettings(c, "books", {
        values: input.values,
        reason: input.reason || undefined,
        tenant_id: null,
        expected_version: view.global_meta?.version ?? 0,
      }),
  );
  const [open, setOpen] = useState(false);
  if (!schema) return null;
  const value = {
    tax_rate_overrides:
      (view.global?.tax_rate_overrides as
        Record<string, unknown> | undefined) ?? {},
  };
  const current = Object.entries(
    value.tax_rate_overrides as Record<
      string,
      Record<string, unknown> | undefined
    >,
  ).flatMap(([cc, codes]) =>
    Object.keys(codes ?? {}).map((code) => `${cc} ${code}`),
  );
  return (
    <section aria-labelledby="overrides-h">
      <SectionTitle
        id="overrides-h"
        description="A rate change needs a source URL or reference and an effective date (today for an immediate correction); it applies to new documents from that date. A country only lists its own codes; 0 % codes stay 0. Workspaces' stored codes and products move to the new rate on that date (books.tax_rate_switch, hourly)."
        aside={
          <Link
            to="/modules/books?tab=settings"
            className={buttonClass({ variant: "link", size: "sm" })}
          >
            All books settings
          </Link>
        }
      >
        Operator overrides
      </SectionTitle>
      {!open ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-5 py-4">
          <p className="text-sm text-fg-muted">
            {current.length
              ? `Overridden now: ${current.join(", ")}.`
              : "No rate is overridden: every country uses its built-in research rates."}
          </p>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => setOpen(true)}
            aria-expanded={false}
            aria-controls="overrides-panel"
          >
            {canWrite ? "Edit overrides" : "Show overrides"}
          </Button>
        </div>
      ) : (
        <div id="overrides-panel" className="flex flex-col gap-2">
          <div className="flex justify-end">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setOpen(false)}
              aria-expanded
              aria-controls="overrides-panel"
            >
              Hide overrides
            </Button>
          </div>
          <SettingsPanel
            title="Rate overrides"
            description={
              <>
                Global layer of the books setting{" "}
                <code className="font-mono text-xs">tax_rate_overrides</code>.
                Tenant values are ignored.{" "}
                {canWrite
                  ? "Saved changes are validated and audited."
                  : NO_PERMISSION}
              </>
            }
            schema={schema}
            value={value}
            scopeLabel="every workspace in that country"
            readOnly={!canWrite}
            version={`${view.global_meta?.version ?? 0}`}
            onSave={async ({ changes, reason }) => {
              const next = await save.mutateAsync({
                values: patchFromChanges(changes),
                reason,
              });
              qc.setQueryData(opsKeys.settings("books", null), next);
              void qc.invalidateQueries({ queryKey: ["ops", "audit"] });
              toast({
                tone: "ok",
                title: "Overrides saved",
                description:
                  "New documents use the changed rates from their effective dates.",
              });
            }}
          />
        </div>
      )}
    </section>
  );
}
