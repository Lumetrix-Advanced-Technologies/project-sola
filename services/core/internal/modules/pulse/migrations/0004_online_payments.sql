-- owletly pulse: online payments (ADR-0021). The provider's actual fee of every online payment of an order replaces the
-- gateway_fee_bps estimate in the order's economics (gateway_fee_minor → net profit).
ALTER TABLE pulse.order_costs ADD COLUMN online jsonb NOT NULL DEFAULT '{}'::jsonb;
COMMENT ON COLUMN pulse.order_costs.online IS '{payments attempt id: {provider, captured_minor, refunded_minor, lost_minor, fee_minor}} from payments.* events';
