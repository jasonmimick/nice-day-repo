-- Tenant-isolation and audit checks against the real schema. Run by
-- scripts/db-check.sh on a throwaway database; any failed check raises.
\set ON_ERROR_STOP 1

-- Seed as the app role: two orgs, one fleet/node/token and one audit row in org A.
SET ROLE nd_check_app;
BEGIN; SET LOCAL app.org_id = '11111111-1111-1111-1111-111111111111';
INSERT INTO orgs (id, slug, name, region) VALUES (app_org(), 'org-a', 'A', 'us');
INSERT INTO fleets (id, org_id, slug, name) VALUES ('aaaaaaaa-0000-0000-0000-000000000001', app_org(), 'ci', 'CI');
INSERT INTO nodes (id, org_id, fleet_id, name, created_by) VALUES ('aaaaaaaa-0000-0000-0000-0000000000a1', app_org(), 'aaaaaaaa-0000-0000-0000-000000000001', 'build-07', 'test');
INSERT INTO node_tokens (id, org_id, fleet_id, node_id, sha256, created_by) VALUES ('0123456789abcdef', app_org(), 'aaaaaaaa-0000-0000-0000-000000000001', 'aaaaaaaa-0000-0000-0000-0000000000a1', sha256('x'), 'test');
INSERT INTO audit_heads (org_id) VALUES (app_org());
INSERT INTO audit_events (org_id, seq, actor_type, actor_id, actor_label, action, prev_hash, hash)
  VALUES (app_org(), 1, 'system', 's', 's', 'test', sha256('a'), sha256('b'));
COMMIT;
BEGIN; SET LOCAL app.org_id = '22222222-2222-2222-2222-222222222222';
INSERT INTO orgs (id, slug, name, region) VALUES (app_org(), 'org-b', 'B', 'eu');
COMMIT;

-- 1. Org B sees none of org A's rows.
BEGIN; SET LOCAL app.org_id = '22222222-2222-2222-2222-222222222222';
DO $$ BEGIN
  IF (SELECT count(*) FROM fleets) <> 0 THEN RAISE 'FAIL: B sees A fleets'; END IF;
  IF (SELECT count(*) FROM nodes) <> 0 THEN RAISE 'FAIL: B sees A nodes'; END IF;
  IF (SELECT count(*) FROM node_tokens) <> 0 THEN RAISE 'FAIL: B sees A tokens'; END IF;
  IF (SELECT count(*) FROM audit_events) <> 0 THEN RAISE 'FAIL: B sees A audit'; END IF;
  IF (SELECT count(*) FROM orgs) <> 1 THEN RAISE 'FAIL: B sees other orgs'; END IF;
END $$;
COMMIT;

-- 2. No tenant set: nothing is visible.
DO $$ BEGIN
  IF (SELECT count(*) FROM nodes) <> 0 OR (SELECT count(*) FROM orgs) <> 0 THEN
    RAISE 'FAIL: rows visible without app.org_id';
  END IF;
END $$;

-- 3. Writing a row for another org fails.
BEGIN; SET LOCAL app.org_id = '22222222-2222-2222-2222-222222222222';
DO $$ BEGIN
  INSERT INTO fleets (org_id, slug, name) VALUES ('11111111-1111-1111-1111-111111111111', 'evil', 'x');
  RAISE 'FAIL: cross-tenant insert allowed';
EXCEPTION WHEN insufficient_privilege THEN NULL;
END $$;
COMMIT;

-- 4. The app cannot update or delete audit rows.
BEGIN; SET LOCAL app.org_id = '11111111-1111-1111-1111-111111111111';
DO $$ BEGIN
  UPDATE audit_events SET action = 'x';
  RAISE 'FAIL: audit update allowed';
EXCEPTION WHEN insufficient_privilege THEN NULL;
END $$;
DO $$ BEGIN
  DELETE FROM audit_events;
  RAISE 'FAIL: audit delete allowed';
EXCEPTION WHEN insufficient_privilege THEN NULL;
END $$;
COMMIT;

-- 5. The pre-tenant token lookup works and returns the right tenant.
DO $$ BEGIN
  IF (SELECT org_id FROM auth_node_token('0123456789abcdef')) IS DISTINCT FROM '11111111-1111-1111-1111-111111111111'::uuid THEN
    RAISE 'FAIL: auth_node_token';
  END IF;
  IF EXISTS (SELECT 1 FROM auth_node_token('ffffffffffffffff')) THEN RAISE 'FAIL: unknown token found'; END IF;
END $$;
RESET ROLE;
SET ROLE nd_check_app;
-- 7. Users: created through ensure_user; visible only to orgs they belong to.
DO $$ DECLARE u uuid; BEGIN
  u := ensure_user('Dev@Example.test', 'Dev');
  IF ensure_user('dev@example.test', '') <> u THEN RAISE 'FAIL: ensure_user not idempotent'; END IF;
  IF (SELECT count(*) FROM users) <> 0 THEN RAISE 'FAIL: user visible without membership'; END IF;
END $$;

-- 8. A soft-deleted fleet's node tokens stop authenticating.
BEGIN; SET LOCAL app.org_id = '11111111-1111-1111-1111-111111111111';
UPDATE fleets SET deleted_at = now() WHERE org_id = app_org();
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM auth_node_token('0123456789abcdef')) THEN RAISE 'FAIL: token of deleted fleet works'; END IF;
END $$;
ROLLBACK;

-- 9. Worker helpers work without a tenant; partitions get created.
DO $$ BEGIN
  IF (SELECT count(*) FROM live_org_ids()) <> 2 THEN RAISE 'FAIL: live_org_ids'; END IF;
  PERFORM ensure_month_partitions(DATE '2027-01-15');
  PERFORM ensure_month_partitions(DATE '2027-01-15');
END $$;
BEGIN; SET LOCAL app.org_id = '11111111-1111-1111-1111-111111111111';
INSERT INTO outbox (org_id, topic, payload) VALUES (app_org(), 'siem', '{}');
COMMIT;
DO $$ DECLARE n int; BEGIN
  SELECT count(*) INTO n FROM outbox_claim(10, interval '1 minute');
  IF n <> 1 THEN RAISE 'FAIL: outbox_claim got %', n; END IF;
  SELECT count(*) INTO n FROM outbox_claim(10, interval '1 minute');
  IF n <> 0 THEN RAISE 'FAIL: leased row claimed twice'; END IF;
  IF drop_month_partitions_before(DATE '2027-02-01') <> 2 THEN RAISE 'FAIL: partition drop'; END IF;
END $$;
RESET ROLE;

-- 6. The retention role cannot see or delete events younger than retention.
SET ROLE niceday_retention;
DO $$ BEGIN
  IF (SELECT count(*) FROM audit_events) <> 0 THEN RAISE 'FAIL: retention sees fresh events'; END IF;
  DELETE FROM audit_events;
END $$;
RESET ROLE;
SET ROLE nd_check_app;
BEGIN; SET LOCAL app.org_id = '11111111-1111-1111-1111-111111111111';
DO $$ BEGIN
  IF (SELECT count(*) FROM audit_events) <> 1 THEN RAISE 'FAIL: retention deleted a fresh event'; END IF;
END $$;
COMMIT;
RESET ROLE;

SELECT 'rls_check: all checks passed' AS result;
