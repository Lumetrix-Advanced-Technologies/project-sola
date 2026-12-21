-- owletly books: money collected by a store / marketplace platform for the merchant (owletly connect, ADR-0025 §2,
-- D-742). Forward-only.
--
-- Payment method 'platform': the channel (Shopify Payments, Daraz, Amazon, Whop, ...) collected the buyer's money
-- and pays the merchant out later. Such a payment is posted Dr <the connection's clearing account> / Cr customer
-- advances or AR (the account comes from contracts.PaymentInput.AccountCode); the channel's payout then clears it
-- (Dr bank, Dr fees / Cr clearing, posted by connect through contracts.Ledger). owletly never holds the money (D-587).
ALTER TABLE books.payments DROP CONSTRAINT IF EXISTS payments_method_check;
ALTER TABLE books.payments ADD CONSTRAINT payments_method_check
  CHECK (method IN ('cash','bank','bkash','nagad','cod_courier','card','platform'));
