-- owletly connect, 2026-12-05 last leftovers. Forward-only, additive.
--
-- channel_remitted_tax_minor  tax the channel charged the buyer and collects and remits itself (Amazon marketplace
--                             facilitator: US states, UK / EU deemed supplier), in the order link's currency. The
--                             order was imported net of it and untaxed (sales source.marketplace
--                             .channel_remitted_tax_minor records the same amount); it is never the merchant's tax and
--                             never in tax_minor. Filled at import (and on a failed import); 0 for every other order.
ALTER TABLE connect.order_links
  ADD COLUMN channel_remitted_tax_minor bigint NOT NULL DEFAULT 0 CHECK (channel_remitted_tax_minor >= 0);
