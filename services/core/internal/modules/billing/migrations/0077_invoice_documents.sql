-- owletly billing 0077 (2026-12-23, E13): the rendered Mushak-6.3 / tax-invoice document of an invoice.
-- One PDF per invoice and label language (bn, en), rendered by job billing.document when a Bangladesh invoice is issued
-- (or on the first download when the link is used before the job ran) and kept with the invoice for as long as the
-- invoice is: it is a tax record. The bytes live in the database, like notify's feedback screenshots: the production
-- stack has no object store (ADR-0026), a document is tens of kilobytes (subset fonts) and the backup covers it with the
-- invoice it belongs to. size_bytes is capped at 2 MiB (the renderer refuses anything larger); the hash lets a
-- re-render be compared with what was served.
CREATE TABLE billing.invoice_documents (
  tenant_id    uuid NOT NULL REFERENCES platform.tenants (id),
  invoice_id   uuid NOT NULL REFERENCES billing.invoices (id),
  lang         text NOT NULL CHECK (lang IN ('bn', 'en')),
  content_type text NOT NULL DEFAULT 'application/pdf' CHECK (content_type = 'application/pdf'),
  size_bytes   integer NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 2097152),
  sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  data         bytea NOT NULL,
  rendered_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, invoice_id, lang)
);
SELECT platform.enable_tenant_rls('billing.invoice_documents');
