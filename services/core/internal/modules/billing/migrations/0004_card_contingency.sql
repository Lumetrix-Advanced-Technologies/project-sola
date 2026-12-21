-- owletly billing 0004: the Bangladesh card contingency for Owletly's own subscription (Flow A; founders 2026-12-03,
-- D-585 / D-586; DORMANT until an operator switches flag billing.bd_card_contingency on).
--
--   subscriptions.contingency   'bd_card' marks a Bangladeshi workspace whose subscription moved to the card rail
--                               (Stripe Billing on the team's Stripe account, issuer and holder Lumetrix, USD) through
--                               the contingency. It is the only way a Bangladeshi workspace can be on the stripe rail;
--                               it lets that subscription's invoices be issued by Lumetrix (the ADR-0022 country lock
--                               relaxed for exactly this case) and is cleared when the card subscription ends and the
--                               workspace returns to its own rail. NULL for every other subscription.

ALTER TABLE billing.subscriptions
  ADD COLUMN contingency text CHECK (contingency IS NULL OR contingency IN ('bd_card'));

-- ops' contingency panel counts the workspaces on the card rail (platform read; a handful of rows at most)
CREATE INDEX subscriptions_contingency_idx ON billing.subscriptions (contingency) WHERE contingency IS NOT NULL;
