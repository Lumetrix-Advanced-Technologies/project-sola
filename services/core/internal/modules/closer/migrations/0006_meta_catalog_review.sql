-- Meta data deletion requests and Meta catalog connections (owletly connect run 4, 2026-12-05). The erasure job also
-- asks connect to flag the Meta catalog connections the same Facebook user granted (matched by the user hash) for an
-- operator's review; the request keeps how many it flagged.
ALTER TABLE closer.meta_data_deletions ADD COLUMN catalog_flagged int NOT NULL DEFAULT 0 CHECK (catalog_flagged >= 0);
