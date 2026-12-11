-- billing 0021 (2026-12-07): customers who withhold VAT at source (founders' P2-07 option 1, D-1053, alpha-plan P2u).
-- Numbered apart from billing's own sequence on purpose (another engineer builds billing in parallel; forward-only,
-- gaps allowed).
--
-- A Bangladeshi workspace's "we withhold VAT at source" declaration now needs its BIN AND an operator's review before
-- any invoice is issued net of VAT; until then VAT is charged in full. Changing the declaration or the BIN clears
-- the review. The Mushak-6.6 certificate of each invoice paid net of VAT is due within withholding.certificate_days
-- (30) of payment: owners are reminded before and told when it is late, and the named chaser (withholding.chaser_*)
-- gets a daily list of late certificates.
ALTER TABLE billing.tax_profiles
  ADD COLUMN withholding_review      text NOT NULL DEFAULT '' CHECK (withholding_review IN ('', 'approved', 'rejected')),
  ADD COLUMN withholding_reviewed_at timestamptz,
  ADD COLUMN withholding_reviewed_by text NOT NULL DEFAULT '' CHECK (length(withholding_reviewed_by) <= 200),
  ADD COLUMN withholding_review_note text NOT NULL DEFAULT '' CHECK (length(withholding_review_note) <= 500);

-- certificate deadline alerts, each sent once per invoice (the chaser's daily list is deduplicated by notify)
ALTER TABLE billing.invoices
  ADD COLUMN vds_reminded_at timestamptz,
  ADD COLUMN vds_overdue_at  timestamptz;
CREATE INDEX invoices_vds_pending_idx ON billing.invoices (paid_at) WHERE vds_status = 'pending';
