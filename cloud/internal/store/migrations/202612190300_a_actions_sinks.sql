-- 202612190300_a_actions_sinks (builder A)
--
-- node_action_keys: dedupes node actions. A node resends unacknowledged actions
-- with its next report, so the same (node, lot id, action, action time) can arrive
-- more than once. node_actions is partitioned by received_at, so it cannot carry a
-- unique index on these columns; this table does, and ingest inserts here first
-- with ON CONFLICT DO NOTHING.
CREATE TABLE node_action_keys (
  org_id      uuid NOT NULL,
  node_id     uuid NOT NULL,
  lot_id      text NOT NULL,
  action      text NOT NULL CHECK (action IN ('tow', 'crush')),
  action_time timestamptz NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, node_id, lot_id, action, action_time),
  FOREIGN KEY (org_id, node_id) REFERENCES nodes(org_id, id)
);
ALTER TABLE node_action_keys ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON node_action_keys USING (org_id = app_org()) WITH CHECK (org_id = app_org());
GRANT SELECT, INSERT, DELETE ON node_action_keys TO niceday_app;

-- Sink verification and failure state (docs/ARCHITECTURE.md, customer sink safety).
ALTER TABLE audit_sinks ADD COLUMN verified_at timestamptz;
ALTER TABLE audit_sinks ADD COLUMN failing_since timestamptz;
CREATE INDEX audit_sinks_org ON audit_sinks (org_id);
CREATE INDEX node_actions_time ON node_actions (org_id, action_time);
