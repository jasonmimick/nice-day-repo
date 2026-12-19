-- 202612190400_a_audit_archive (builder A)
-- Progress of the export to our own Object Lock archive bucket, per org.
-- (Customer sinks keep their own progress in audit_sinks.exported_seq.)
ALTER TABLE audit_heads ADD COLUMN archived_seq bigint NOT NULL DEFAULT 0;
