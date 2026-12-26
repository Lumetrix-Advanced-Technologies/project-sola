-- owletly stock: branch transfers with transit (public beta, track B6; flag stock.branch_transfers). A transfer asks
-- for goods from one branch's warehouse to another's: requested → dispatched → received, or cancelled (before the
-- dispatch, or after it when the goods come back). Every quantity change is an ordinary double-entry operation
-- (recordOperation): the dispatch moves source → VIRTUAL/TRANSIT under the source branch, the receipt moves
-- transit → destination under the destination branch, and a short or long count books the difference as a write-off
-- (transit → scrap) or an adjustment (adjustment → destination) under the destination branch. The transfer row only
-- records the request, the counts and which operations did the work.
CREATE TABLE stock.transfers (
  id                       uuid PRIMARY KEY,
  tenant_id                uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  number                   text NOT NULL, -- TR-<year>-NNNN from stock.sequences
  state                    text NOT NULL CHECK (state IN ('requested', 'dispatched', 'received', 'cancelled')),
  source_branch_id         uuid NOT NULL,
  source_warehouse_id      uuid NOT NULL,
  destination_branch_id    uuid NOT NULL,
  destination_warehouse_id uuid NOT NULL,
  note                     text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
  cancel_reason            text NOT NULL DEFAULT '' CHECK (length(cancel_reason) <= 500),
  requested_by             text NOT NULL DEFAULT '',
  dispatched_by            text NOT NULL DEFAULT '',
  received_by              text NOT NULL DEFAULT '',
  dispatch_operation_id    uuid, -- source → transit
  receive_operation_id     uuid, -- transit → destination (NULL when nothing arrived)
  write_off_operation_id   uuid, -- the short count: transit → scrap
  adjustment_operation_id  uuid, -- the long count: adjustment → destination
  return_operation_id      uuid, -- cancelled after the dispatch: transit → source
  version                  int NOT NULL DEFAULT 1,
  created_at               timestamptz NOT NULL,
  updated_at               timestamptz NOT NULL,
  dispatched_at            timestamptz,
  received_at              timestamptz,
  cancelled_at             timestamptz,
  CONSTRAINT transfers_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT transfers_tenant_number_uq UNIQUE (tenant_id, number),
  CONSTRAINT transfers_source_branch_fk FOREIGN KEY (tenant_id, source_branch_id) REFERENCES stock.branches (tenant_id, id),
  CONSTRAINT transfers_destination_branch_fk FOREIGN KEY (tenant_id, destination_branch_id) REFERENCES stock.branches (tenant_id, id),
  CONSTRAINT transfers_source_warehouse_fk FOREIGN KEY (tenant_id, source_warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT transfers_destination_warehouse_fk FOREIGN KEY (tenant_id, destination_warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT transfers_dispatch_op_fk FOREIGN KEY (tenant_id, dispatch_operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT transfers_receive_op_fk FOREIGN KEY (tenant_id, receive_operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT transfers_write_off_op_fk FOREIGN KEY (tenant_id, write_off_operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT transfers_adjustment_op_fk FOREIGN KEY (tenant_id, adjustment_operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT transfers_return_op_fk FOREIGN KEY (tenant_id, return_operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT transfers_warehouses_ck CHECK (source_warehouse_id <> destination_warehouse_id),
  CONSTRAINT transfers_dispatched_ck CHECK (state = 'requested' OR (state = 'cancelled' AND dispatched_at IS NULL)
    OR (dispatched_at IS NOT NULL AND dispatch_operation_id IS NOT NULL)),
  CONSTRAINT transfers_received_ck CHECK (state <> 'received' OR received_at IS NOT NULL),
  CONSTRAINT transfers_cancelled_ck CHECK (state <> 'cancelled' OR cancelled_at IS NOT NULL)
);
CREATE INDEX transfers_tenant_created_idx ON stock.transfers (tenant_id, created_at DESC, id DESC);
CREATE INDEX transfers_tenant_source_idx ON stock.transfers (tenant_id, source_branch_id, state);
CREATE INDEX transfers_tenant_destination_idx ON stock.transfers (tenant_id, destination_branch_id, state);
SELECT platform.enable_tenant_rls('stock.transfers');
COMMENT ON TABLE stock.transfers IS 'Branch transfers through transit: requested → dispatched → received | cancelled (B6)';

-- One line per product: what was asked for, what left the source (set at the dispatch) and what the destination
-- counted (set at the receipt). The lots that travelled are the dispatch operation's moves.
CREATE TABLE stock.transfer_lines (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  transfer_id    uuid NOT NULL,
  line_no        int NOT NULL CHECK (line_no >= 1),
  product_id     uuid NOT NULL,
  requested_qty  numeric(18,4) NOT NULL CHECK (requested_qty > 0),
  dispatched_qty numeric(18,4) CHECK (dispatched_qty >= 0),
  received_qty   numeric(18,4) CHECK (received_qty >= 0),
  CONSTRAINT transfer_lines_transfer_fk FOREIGN KEY (tenant_id, transfer_id) REFERENCES stock.transfers (tenant_id, id),
  CONSTRAINT transfer_lines_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT transfer_lines_no_uq UNIQUE (tenant_id, transfer_id, line_no),
  CONSTRAINT transfer_lines_product_uq UNIQUE (tenant_id, transfer_id, product_id),
  CONSTRAINT transfer_lines_received_ck CHECK (received_qty IS NULL OR dispatched_qty IS NOT NULL)
);
CREATE INDEX transfer_lines_product_idx ON stock.transfer_lines (tenant_id, product_id);
SELECT platform.enable_tenant_rls('stock.transfer_lines');
