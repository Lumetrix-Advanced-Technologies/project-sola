-- owletly billing 0078 (2026-12-23, beta E15): the seller's legal line as last sent to the provider for the
-- workspace's provider-held customer (Stripe invoice_settings.footer: "Owletly is a business name of <legal name>,
-- ABN …"). The line is set when the customer is created and refreshed when the issuer setting changes (an operator
-- records the ABN or the full legal name in ops): the sweep compares this column with the current line and updates
-- the customer whose line differs, so a customer created before the ABN was recorded prints it on its next invoice.
-- NULL = never sent (no provider customer, or a row from before this file: the next sweep sends the line once).
ALTER TABLE billing.subscriptions ADD COLUMN provider_invoice_footer text;
