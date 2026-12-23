-- The implicit main branch of every workspace (public beta, track B1). Branches live in stock (stock.branches),
-- but sales.orders, stock.operations, books.journal_lines and pulse.order_economics all carry a denormalised
-- branch_id, and every workspace that existed before the branch dimension is backfilled to ITS default branch.
-- The modules migrate in topological order (identity, books, stock, …), so books' backfill runs before
-- stock.branches exists and no module may read another module's schema (D-048). The default branch id is
-- therefore DETERMINISTIC: a UUID v3 (RFC 4122, MD5) of this namespace and the tenant id, computed here in SQL
-- and, byte for byte, by contracts.DefaultBranchID in Go (uuid.NewMD5), so stock's migration creates the default
-- branch under the id that books', sales' and pulse's backfills — and the Go fallback when the Branches port is
-- absent — already wrote. The namespace is contracts.DefaultBranchNamespace; TestDefaultBranchIDMatchesTheDatabase
-- (modules/stock) fails if the two drift.
CREATE OR REPLACE FUNCTION platform.default_branch_id(tenant_id uuid) RETURNS uuid
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  WITH h AS (
    SELECT md5(decode('b7a1c2d3e4f5401a9b8c7d6e5f403001', 'hex') || decode(replace(tenant_id::text, '-', ''), 'hex')) AS hex
  )
  SELECT overlay(
           overlay(hex placing '3' from 13 for 1)                                                     -- version 3
           placing substr('89ab', (('x' || substr(hex, 17, 1))::bit(4)::int & 3) + 1, 1) from 17 for 1 -- RFC 4122 variant
         )::uuid
  FROM h
$$;
COMMENT ON FUNCTION platform.default_branch_id(uuid) IS 'The id of a workspace''s implicit main branch: UUID v3 of contracts.DefaultBranchNamespace and the tenant id';
