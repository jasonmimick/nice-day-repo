-- 202612190500_a_retention_reenroll (builder A)

-- Retention may delete an audit row only after every enabled sink (and our
-- archive) exported it. The retention login reads export progress, and nothing
-- else, from these two tables: column grants plus a read-only policy.
GRANT SELECT (org_id, exported_seq, enabled) ON audit_sinks TO niceday_retention;
CREATE POLICY retention_progress ON audit_sinks FOR SELECT TO niceday_retention USING (true);
GRANT SELECT (org_id, archived_seq) ON audit_heads TO niceday_retention;
CREATE POLICY retention_progress ON audit_heads FOR SELECT TO niceday_retention USING (true);

-- Re-enrolling a deleted node's name, or re-creating a deleted fleet's slug,
-- must work: uniqueness applies to live rows only. (The (org_id, id) keys that
-- foreign keys use are unchanged.)
ALTER TABLE nodes DROP CONSTRAINT nodes_org_id_fleet_id_name_key;
CREATE UNIQUE INDEX nodes_live_name ON nodes (org_id, fleet_id, name) WHERE deleted_at IS NULL;
ALTER TABLE fleets DROP CONSTRAINT fleets_org_id_slug_key;
CREATE UNIQUE INDEX fleets_live_slug ON fleets (org_id, slug) WHERE deleted_at IS NULL;
