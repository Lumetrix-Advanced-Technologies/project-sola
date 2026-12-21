-- owletly connect 0006 (follow-up 2026-12-04): MCP usage per workspace, API key and hour, for the ops health of the
-- open platform (calls, tool calls, errors, refusals, rate limiting). Counters only: never a tool's inputs or outputs.
CREATE TABLE connect.mcp_usage (
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  api_key_id    uuid NOT NULL,
  hour          timestamptz NOT NULL CHECK (extract(epoch FROM hour)::bigint % 3600 = 0), -- the UTC hour
  requests      int NOT NULL DEFAULT 0 CHECK (requests >= 0),     -- authenticated JSON-RPC requests
  tool_calls    int NOT NULL DEFAULT 0 CHECK (tool_calls >= 0),   -- tools/call
  errors        int NOT NULL DEFAULT 0 CHECK (errors >= 0),       -- JSON-RPC errors and tool results with isError
  refused       int NOT NULL DEFAULT 0 CHECK (refused >= 0),      -- scope / flag refusals (403)
  rate_limited  int NOT NULL DEFAULT 0 CHECK (rate_limited >= 0), -- per-key limit (429)
  last_call_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, api_key_id, hour)
);
CREATE INDEX mcp_usage_hour_idx ON connect.mcp_usage (hour);
SELECT platform.enable_tenant_rls('connect.mcp_usage');
COMMENT ON TABLE connect.mcp_usage IS 'MCP server usage counters per workspace, key and hour (ops health; pruned after 30 days)';
