-- owletly payments 0009 (2026-12-18, BUG-1002): a refund is claimed before its provider call. sending_since is set,
-- in one locked update, just before payments calls the provider's refund API, and cleared when the provider's answer is
-- recorded or the call is known not to have reached the provider (a retryable error before sending). While it is set
-- and younger than the in-flight window, no other caller (the reconcile job, the ops reconcile action) sends the refund.
-- Once it is older, the call ended without its answer recorded (a crash, a failed write): a provider that honours the
-- refund's idempotency key (Stripe, SSLCommerz) gets it again; bKash, whose refund call takes no key, never does — the
-- refund goes to the merchant as a pending manual refund. NULL on every existing row: nothing is being sent.
ALTER TABLE payments.refunds ADD COLUMN sending_since timestamptz;
