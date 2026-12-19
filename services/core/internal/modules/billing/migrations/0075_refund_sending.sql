-- owletly billing 0075 (2026-12-18, BUG-1002): a refund Owletly owes is claimed before its provider call.
-- sending_since is set, in one locked update, just before job billing.refund (or an operator's retry) calls the
-- provider's refund API, and cleared when the outcome is recorded (any status other than pending) or the call is known
-- not to have reached the provider (a retryable error before sending). While it is set and younger than the in-flight
-- window, no second call is made (409 refund_in_flight; the job tries again later). Once it is older, the call ended
-- without its outcome recorded (a crash, a failed write): Stripe and the simulator, which honour the idempotency key,
-- get it again; bKash, whose refund call takes no key, never does — the refund waits for an operator (manual_required).
-- NULL on every existing row: nothing is being sent.
ALTER TABLE billing.payment_refunds ADD COLUMN sending_since timestamptz;
