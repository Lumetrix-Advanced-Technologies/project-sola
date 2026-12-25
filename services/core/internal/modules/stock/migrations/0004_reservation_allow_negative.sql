-- owletly stock: reservations held past the stock on hand (public beta, track B3). A POS register that sells past its
-- stock (pos.registers.allow_negative) reserves with contracts.ReserveRequest.AllowNegative: the shortfall is held on
-- the warehouse's primary location as the allow_negative_stock setting would hold it, and the commit at the counter
-- may take the quant below zero. Every other reservation keeps the tenant's setting. Existing rows: false.
ALTER TABLE stock.reservations ADD COLUMN allow_negative boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN stock.reservations.allow_negative IS 'Held past the stock on hand (a POS register selling past its stock); the commit may take quants below zero';
