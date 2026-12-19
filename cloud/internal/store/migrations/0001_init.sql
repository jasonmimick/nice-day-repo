-- 0001_init: initial schema for Nice Day Cloud.
--
-- Rules (see docs/ARCHITECTURE.md):
--   * Every tenant-owned table has org_id and a row-level security policy on it.
--   * Migrations run as the owner role (niceday_owner on managed Postgres; never a
--     superuser in production). The application connects as a login role in
--     niceday_app, which owns nothing, so RLS always applies to it. FORCE ROW LEVEL
--     SECURITY is deliberately not used: the SECURITY DEFINER lookups below run as
--     the owner and must see across tenants, and managed Postgres (RDS, Cloud SQL,
--     Azure) does not give the owner BYPASSRLS.
--   * The app sets app.org_id in every transaction with
--     SELECT set_config('app.org_id', $1, true)  (transaction-local, like SET LOCAL,
--     but it takes a bind parameter; SET cannot). If it is unset, app_org() is
--     NULL and every policy matches no rows.
--   * Database roles (all NOLOGIN groups; login roles are created by
--     `cloud migrate` from secrets, see docs/ARCHITECTURE.md):
--       niceday_app        api and ingest logins: DML under RLS, auth lookups
--       niceday_worker     worker login (also in niceday_app): cross-org worker
--                          functions (outbox, partitions, org list)
--       niceday_retention  retention login only: deletes expired audit rows
--   * SECURITY DEFINER functions set search_path = public, pg_temp so a temp
--     table cannot shadow a real one.
--   * Lookups that must happen before the tenant is known (token id -> tenant) go
--     through the SECURITY DEFINER functions at the end of this file only.
--   * audit_events cannot be updated or deleted except by niceday_retention.

DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'niceday_app') THEN
    CREATE ROLE niceday_app NOLOGIN;
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'niceday_worker') THEN
    CREATE ROLE niceday_worker NOLOGIN;
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'niceday_retention') THEN
    CREATE ROLE niceday_retention NOLOGIN;
  END IF;
END $$;

CREATE FUNCTION app_org() RETURNS uuid LANGUAGE sql STABLE AS
$$ SELECT nullif(current_setting('app.org_id', true), '')::uuid $$;

-- Orgs and identity ---------------------------------------------------------

CREATE TABLE orgs (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  slug          text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
  name          text NOT NULL,
  region        text NOT NULL CHECK (region IN ('us', 'eu')),
  plan          text NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'team', 'enterprise')),
  force_observe boolean NOT NULL DEFAULT false,
  path_mode     text NOT NULL DEFAULT 'full' CHECK (path_mode IN ('full', 'hashed', 'none')),
  sso_enforced  boolean NOT NULL DEFAULT false,
  audit_retention_days integer NOT NULL DEFAULT 365 CHECK (audit_retention_days BETWEEN 90 AND 2557),
  created_at    timestamptz NOT NULL DEFAULT now(),
  deleted_at    timestamptz
);

-- Users are global within a cell. They are reached through memberships, by the
-- session lookup function, or by SCIM within one org.
CREATE TABLE users (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email       text NOT NULL UNIQUE CHECK (email = lower(email)),
  name        text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
  org_id           uuid NOT NULL REFERENCES orgs(id),
  user_id          uuid NOT NULL REFERENCES users(id),
  role             text NOT NULL CHECK (role IN ('owner', 'admin', 'viewer', 'auditor', 'member')), -- member: fleet bindings only
  source           text NOT NULL CHECK (source IN ('invite', 'scim', 'sso_jit', 'signup')),
  scim_external_id text,
  active           boolean NOT NULL DEFAULT true,
  created_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, user_id),
  UNIQUE (org_id, scim_external_id)
);

-- Enterprise: role bound to one fleet instead of the whole org.
CREATE TABLE fleet_role_bindings (
  org_id    uuid NOT NULL REFERENCES orgs(id),
  user_id   uuid NOT NULL REFERENCES users(id),
  fleet_id  uuid NOT NULL,
  role      text NOT NULL CHECK (role IN ('admin', 'viewer')),
  PRIMARY KEY (org_id, user_id, fleet_id)
);

CREATE TABLE org_domains (
  org_id       uuid NOT NULL REFERENCES orgs(id),
  domain       text NOT NULL CHECK (domain = lower(domain)),
  verify_token text NOT NULL,
  verified_at  timestamptz,
  PRIMARY KEY (org_id, domain)
);
-- Unique only once verified: an unverified claim must not block the real owner,
-- and an insert must not reveal that another org has added the domain.
CREATE UNIQUE INDEX org_domains_verified ON org_domains (domain) WHERE verified_at IS NOT NULL;

CREATE TABLE sso_connections (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id            uuid NOT NULL REFERENCES orgs(id),
  kind              text NOT NULL CHECK (kind IN ('oidc', 'saml')),
  config            jsonb NOT NULL,          -- issuer, client id, IdP metadata URL/XML; no secrets
  secret_ciphertext bytea,                   -- OIDC client secret, KMS envelope-encrypted
  jit_role          text CHECK (jit_role IN ('viewer', 'auditor')),
  enabled           boolean NOT NULL DEFAULT false,
  created_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, kind)
);

CREATE TABLE scim_group_roles (
  org_id     uuid NOT NULL REFERENCES orgs(id),
  group_id   text NOT NULL,                  -- SCIM group id or display name
  role       text NOT NULL CHECK (role IN ('admin', 'viewer', 'auditor')),
  PRIMARY KEY (org_id, group_id)
);

CREATE TABLE scim_tokens (
  id          text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{16}$'),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  sha256      bytea NOT NULL CHECK (length(sha256) = 32),
  created_by  uuid REFERENCES users(id),
  created_at  timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz,
  revoked_at  timestamptz
);

CREATE TABLE sessions (
  sha256       bytea PRIMARY KEY CHECK (length(sha256) = 32),
  user_id      uuid NOT NULL REFERENCES users(id),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  csrf         text NOT NULL,
  via          text NOT NULL CHECK (via IN ('magic_link', 'oidc', 'saml', 'break_glass')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  revoked_at   timestamptz
);
CREATE INDEX sessions_user ON sessions (org_id, user_id);

-- Fleets, policy, nodes -------------------------------------------------------

CREATE TABLE fleets (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  slug        text NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name        text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  deleted_at  timestamptz,
  UNIQUE (org_id, slug),
  UNIQUE (org_id, id)
);
ALTER TABLE fleet_role_bindings
  ADD FOREIGN KEY (org_id, fleet_id) REFERENCES fleets(org_id, id);

-- The six OSS Policy fields and nothing else (invariant I1).
CREATE TABLE org_policies (
  org_id              uuid PRIMARY KEY REFERENCES orgs(id),
  mode                text    NOT NULL DEFAULT 'observe' CHECK (mode IN ('observe', 'tow')),
  worktree_idle_hours integer NOT NULL DEFAULT 72  CHECK (worktree_idle_hours BETWEEN 1 AND 87600),
  temp_idle_hours     integer NOT NULL DEFAULT 24  CHECK (temp_idle_hours BETWEEN 1 AND 87600),
  branch_idle_hours   integer NOT NULL DEFAULT 168 CHECK (branch_idle_hours BETWEEN 1 AND 87600),
  junk_idle_hours     integer NOT NULL DEFAULT 72  CHECK (junk_idle_hours BETWEEN 1 AND 87600),
  lot_days            integer NOT NULL DEFAULT 7   CHECK (lot_days BETWEEN 1 AND 3650),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  updated_by          text NOT NULL DEFAULT 'system'
);

-- NULL means inherit the org default.
CREATE TABLE fleet_policy_overrides (
  org_id              uuid NOT NULL,
  fleet_id            uuid NOT NULL,
  mode                text    CHECK (mode IN ('observe', 'tow')),
  worktree_idle_hours integer CHECK (worktree_idle_hours BETWEEN 1 AND 87600),
  temp_idle_hours     integer CHECK (temp_idle_hours BETWEEN 1 AND 87600),
  branch_idle_hours   integer CHECK (branch_idle_hours BETWEEN 1 AND 87600),
  junk_idle_hours     integer CHECK (junk_idle_hours BETWEEN 1 AND 87600),
  lot_days            integer CHECK (lot_days BETWEEN 1 AND 3650),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  updated_by          text NOT NULL,
  PRIMARY KEY (org_id, fleet_id),
  FOREIGN KEY (org_id, fleet_id) REFERENCES fleets(org_id, id)
);

CREATE TABLE nodes (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id         uuid NOT NULL,
  fleet_id       uuid NOT NULL,
  name           text NOT NULL CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$' AND name <> 'admin'),
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     text NOT NULL,
  last_report_at timestamptz,
  last_mode      text CHECK (last_mode IN ('observe', 'tow')),
  deleted_at     timestamptz,
  UNIQUE (org_id, fleet_id, name),
  UNIQUE (org_id, id),
  FOREIGN KEY (org_id, fleet_id) REFERENCES fleets(org_id, id)
);

-- Node tokens: ndt_<id>_<secret>. Only the SHA-256 of the whole token is stored,
-- as in the OSS tokens.json. id is unique per cell; it is how ingest finds the tenant.
CREATE TABLE node_tokens (
  id           text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{16}$'),
  org_id       uuid NOT NULL,
  fleet_id     uuid NOT NULL,
  node_id      uuid NOT NULL,
  sha256       bytea NOT NULL CHECK (length(sha256) = 32),
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   text NOT NULL,
  expires_at   timestamptz,               -- NULL: until revoked (OSS behavior)
  valid_until  timestamptz,               -- set on rotation: end of the grace period
  revoked_at   timestamptz,
  FOREIGN KEY (org_id, node_id) REFERENCES nodes(org_id, id)
);
CREATE INDEX node_tokens_node ON node_tokens (org_id, node_id);

CREATE TABLE api_keys (
  id           text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{16}$'),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  fleet_id     uuid,                      -- NULL: whole org
  name         text NOT NULL,
  role         text NOT NULL CHECK (role IN ('admin', 'viewer', 'auditor', 'enroller')),
  sha256       bytea NOT NULL CHECK (length(sha256) = 32),
  created_by   text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  last_used_at timestamptz,
  revoked_at   timestamptz,
  CHECK (role <> 'enroller' OR fleet_id IS NOT NULL),
  FOREIGN KEY (org_id, fleet_id) REFERENCES fleets(org_id, id)
);

-- Reports -------------------------------------------------------------------

CREATE TABLE node_latest_reports (
  org_id      uuid NOT NULL,
  node_id     uuid NOT NULL,
  fleet_id    uuid NOT NULL,
  received_at timestamptz NOT NULL,
  mode        text NOT NULL CHECK (mode IN ('observe', 'tow')),
  auth        text NOT NULL DEFAULT 'node',
  totals      jsonb NOT NULL,             -- {"tow":{"count","bytes"},"review":...,"keep":...,"lot":...}
  items       jsonb NOT NULL,             -- at most 500, after path_mode redaction
  PRIMARY KEY (org_id, node_id),
  FOREIGN KEY (org_id, node_id) REFERENCES nodes(org_id, id)
);

CREATE TABLE report_summaries (
  org_id       uuid NOT NULL,
  fleet_id     uuid NOT NULL,
  node_id      uuid NOT NULL,
  received_at  timestamptz NOT NULL,
  mode         text NOT NULL,
  tow_count    integer NOT NULL, tow_bytes    bigint NOT NULL,
  review_count integer NOT NULL, review_bytes bigint NOT NULL,
  keep_count   integer NOT NULL, keep_bytes   bigint NOT NULL,
  lot_count    integer NOT NULL, lot_bytes    bigint NOT NULL,
  PRIMARY KEY (org_id, node_id, received_at)
) PARTITION BY RANGE (received_at);

CREATE TABLE node_actions (
  org_id      uuid NOT NULL,
  fleet_id    uuid NOT NULL,
  node_id     uuid NOT NULL,
  received_at timestamptz NOT NULL,
  action_time timestamptz NOT NULL,
  action      text NOT NULL CHECK (action IN ('tow', 'crush')),
  lot_id      text NOT NULL,
  kind        text NOT NULL,
  path        text,                       -- NULL when path_mode = none
  path_hmac   bytea,                      -- set when path_mode = hashed
  repo        text,
  agent       text NOT NULL DEFAULT '',   -- inferred from the previous report's items
  bytes       bigint NOT NULL,
  PRIMARY KEY (org_id, node_id, lot_id, action, received_at)
) PARTITION BY RANGE (received_at);

-- Default partitions keep inserts working; the worker creates monthly partitions
-- ahead of time and detaches old ones per plan retention.
CREATE TABLE report_summaries_default PARTITION OF report_summaries DEFAULT;
CREATE TABLE node_actions_default PARTITION OF node_actions DEFAULT;

CREATE TABLE review_items (
  org_id        uuid NOT NULL,
  fleet_id      uuid NOT NULL,
  node_id       uuid NOT NULL,
  item_key      bytea NOT NULL,           -- SHA-256(kind, repo, path): stable across reports
  kind          text NOT NULL,
  path          text,
  path_hmac     bytea,
  repo          text,
  branch        text,
  agent         text NOT NULL DEFAULT '',
  bytes         bigint NOT NULL,
  last_used     timestamptz,
  reason        text NOT NULL,
  first_seen_at timestamptz NOT NULL,
  last_seen_at  timestamptz NOT NULL,
  PRIMARY KEY (org_id, node_id, item_key)
);
CREATE INDEX review_items_agent ON review_items (org_id, fleet_id, agent);

-- One row per node per day with an accepted report. Billing counts these.
CREATE TABLE node_activity (
  org_id   uuid NOT NULL,
  node_id  uuid NOT NULL,
  day      date NOT NULL,
  PRIMARY KEY (org_id, day, node_id)
);

-- Audit ---------------------------------------------------------------------

CREATE TABLE audit_heads (
  org_id  uuid PRIMARY KEY REFERENCES orgs(id),
  seq     bigint NOT NULL DEFAULT 0,
  hash    bytea  NOT NULL DEFAULT '\x0000000000000000000000000000000000000000000000000000000000000000'
);

CREATE TABLE audit_events (
  org_id      uuid NOT NULL REFERENCES orgs(id),
  seq         bigint NOT NULL,
  id          uuid NOT NULL DEFAULT gen_random_uuid(),
  time        timestamptz NOT NULL DEFAULT now(),
  actor_type  text NOT NULL CHECK (actor_type IN ('user', 'api_key', 'node', 'scim', 'system', 'staff')),
  actor_id    text NOT NULL,
  actor_label text NOT NULL,
  action      text NOT NULL,
  target_type text NOT NULL DEFAULT '',
  target_id   text NOT NULL DEFAULT '',
  fleet_id    uuid,
  data        jsonb NOT NULL DEFAULT '{}',
  ip          inet,
  user_agent  text,
  prev_hash   bytea NOT NULL CHECK (length(prev_hash) = 32),
  hash        bytea NOT NULL CHECK (length(hash) = 32),
  PRIMARY KEY (org_id, seq)
);
CREATE INDEX audit_events_time ON audit_events (org_id, time);

-- The retention job may delete a row only once it is past the org's retention,
-- whatever app.org_id it sets (the tenant policy also applies to it), and whether
-- it is the role itself or a login that is a member of it.
CREATE FUNCTION audit_events_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND pg_has_role(current_user, 'niceday_retention', 'USAGE') THEN
    IF OLD.time < now() - make_interval(days => audit_retention_days(OLD.org_id)) THEN
      RETURN OLD;
    END IF;
  END IF;
  RAISE EXCEPTION 'audit_events is append-only';
END $$;
CREATE TRIGGER audit_events_immutable BEFORE UPDATE OR DELETE ON audit_events
  FOR EACH ROW EXECUTE FUNCTION audit_events_immutable();
CREATE TRIGGER audit_events_no_truncate BEFORE TRUNCATE ON audit_events
  FOR EACH STATEMENT EXECUTE FUNCTION audit_events_immutable();

CREATE TABLE audit_sinks (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id            uuid NOT NULL REFERENCES orgs(id),
  kind              text NOT NULL CHECK (kind IN ('s3', 'gcs', 'azblob', 'webhook')),
  config            jsonb NOT NULL,       -- bucket, prefix, region, role ARN, URL, format; no secrets
  secret_ciphertext bytea,                -- webhook HMAC secret, KMS envelope-encrypted
  enabled           boolean NOT NULL DEFAULT true,
  exported_seq      bigint NOT NULL DEFAULT 0,
  last_success_at   timestamptz,
  last_error        text,
  created_at        timestamptz NOT NULL DEFAULT now()
);

-- Outbox: written in the same transaction as the change; drained by the worker.
CREATE TABLE outbox (
  id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  org_id       uuid NOT NULL,
  topic        text NOT NULL,
  payload      jsonb NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  available_at timestamptz NOT NULL DEFAULT now(),
  attempts     integer NOT NULL DEFAULT 0,
  done_at      timestamptz
);
CREATE INDEX outbox_pending ON outbox (available_at) WHERE done_at IS NULL;

-- Billing -------------------------------------------------------------------

CREATE TABLE billing_accounts (
  org_id           uuid PRIMARY KEY REFERENCES orgs(id),
  provider         text NOT NULL CHECK (provider IN ('none', 'stripe', 'aws_marketplace', 'gcp_marketplace', 'azure_marketplace', 'invoice')),
  customer_ref     text,
  subscription_ref text,
  status           text NOT NULL DEFAULT 'active',
  updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE usage_periods (
  org_id        uuid NOT NULL REFERENCES orgs(id),
  period        date NOT NULL CHECK (extract(day FROM period) = 1),
  active_nodes  integer NOT NULL,
  reported_at   timestamptz,
  provider_ref  text,
  PRIMARY KEY (org_id, period)
);

-- Row-level security ----------------------------------------------------------

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'memberships', 'fleet_role_bindings', 'org_domains', 'sso_connections',
    'scim_group_roles', 'scim_tokens', 'sessions', 'fleets', 'org_policies',
    'fleet_policy_overrides', 'nodes', 'node_tokens', 'api_keys',
    'node_latest_reports', 'report_summaries', 'node_actions', 'review_items',
    'node_activity', 'audit_heads', 'audit_events', 'audit_sinks', 'outbox',
    'billing_accounts', 'usage_periods'
  ] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I USING (org_id = app_org()) WITH CHECK (org_id = app_org())', t);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO niceday_app', t);
  END LOOP;
END $$;

-- orgs: a tenant sees only its own row.
ALTER TABLE orgs ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON orgs USING (id = app_org()) WITH CHECK (id = app_org());
-- Creating an org: the app generates the id, sets app.org_id to it, then inserts.
GRANT SELECT, INSERT, UPDATE ON orgs TO niceday_app;

-- users: readable only for members of the current org; writes go through
-- memberships (SCIM, invites) in the same transaction.
ALTER TABLE users ENABLE ROW LEVEL SECURITY;
CREATE POLICY members ON users USING (
  EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = users.id AND m.org_id = app_org()));
-- Inserts go through ensure_user(): a new user has no membership yet, so an
-- INSERT ... RETURNING under this policy could not see its own row.
-- Only name is writable. users is shared across orgs and login is by email, so an
-- org that could change a shared user's email could take over that user in
-- another org. An email change (SCIM, IdP) re-links the membership to
-- ensure_user(new email) instead.
GRANT SELECT, UPDATE (name) ON users TO niceday_app;

-- The audit log is append-only for the app.
REVOKE UPDATE, DELETE ON audit_events FROM niceday_app;
-- niceday_retention is used only by the retention job, through its own login.
-- Never grant it to the app login: policies apply to members of a role.
-- Even this role can only see and delete rows past the org's retention period.
CREATE FUNCTION audit_retention_days(p_org uuid) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT audit_retention_days FROM orgs WHERE id = p_org
$$;
REVOKE ALL ON FUNCTION audit_retention_days(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION audit_retention_days(uuid) TO niceday_retention;
GRANT SELECT, DELETE ON audit_events TO niceday_retention;
CREATE POLICY retention ON audit_events FOR ALL TO niceday_retention
  USING (time < now() - make_interval(days => audit_retention_days(org_id)));
GRANT USAGE ON SEQUENCE outbox_id_seq TO niceday_app;

-- Cross-tenant lookups ------------------------------------------------------
-- Each returns only what is needed to finish authentication; the caller compares
-- the hash in constant time and then opens a tenant transaction with the org id.

CREATE FUNCTION auth_node_token(p_id text)
RETURNS TABLE (org_id uuid, fleet_id uuid, node_id uuid, node_name text, sha256 bytea,
               expires_at timestamptz, valid_until timestamptz, revoked_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT t.org_id, t.fleet_id, t.node_id, n.name, t.sha256, t.expires_at, t.valid_until, t.revoked_at
  FROM node_tokens t
  JOIN nodes n ON n.org_id = t.org_id AND n.id = t.node_id
  JOIN fleets f ON f.org_id = t.org_id AND f.id = t.fleet_id
  JOIN orgs o ON o.id = t.org_id
  WHERE t.id = p_id AND n.deleted_at IS NULL AND f.deleted_at IS NULL AND o.deleted_at IS NULL
$$;

CREATE FUNCTION auth_api_key(p_id text)
RETURNS TABLE (org_id uuid, fleet_id uuid, role text, sha256 bytea,
               expires_at timestamptz, revoked_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT k.org_id, k.fleet_id, k.role, k.sha256, k.expires_at, k.revoked_at
  FROM api_keys k JOIN orgs o ON o.id = k.org_id
  LEFT JOIN fleets f ON f.org_id = k.org_id AND f.id = k.fleet_id
  WHERE k.id = p_id AND o.deleted_at IS NULL
    AND (k.fleet_id IS NULL OR f.deleted_at IS NULL)
$$;

CREATE FUNCTION auth_scim_token(p_id text)
RETURNS TABLE (org_id uuid, sha256 bytea, expires_at timestamptz, revoked_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT s.org_id, s.sha256, s.expires_at, s.revoked_at
  FROM scim_tokens s JOIN orgs o ON o.id = s.org_id
  WHERE s.id = p_id AND o.deleted_at IS NULL
$$;

CREATE FUNCTION auth_session(p_sha256 bytea)
RETURNS TABLE (org_id uuid, user_id uuid, role text, csrf text, via text, expires_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT s.org_id, s.user_id, m.role, s.csrf, s.via, s.expires_at
  FROM sessions s
  JOIN memberships m ON m.org_id = s.org_id AND m.user_id = s.user_id AND m.active
  JOIN orgs o ON o.id = s.org_id
  WHERE s.sha256 = p_sha256 AND s.revoked_at IS NULL AND s.expires_at > now()
    AND o.deleted_at IS NULL
$$;

-- SSO routing by verified email domain, before login.
CREATE FUNCTION sso_for_domain(p_domain text)
RETURNS TABLE (org_id uuid, org_slug text, connection_id uuid, kind text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT o.id, o.slug, c.id, c.kind
  FROM org_domains d
  JOIN orgs o ON o.id = d.org_id
  JOIN sso_connections c ON c.org_id = d.org_id AND c.enabled
  WHERE d.domain = lower(p_domain) AND d.verified_at IS NOT NULL AND o.deleted_at IS NULL
$$;

-- Org slug -> id, for login pages and the org picker. Returns no tenant data.
CREATE FUNCTION org_id_for_slug(p_slug text) RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT id FROM orgs WHERE slug = p_slug AND deleted_at IS NULL
$$;

-- Orgs a user belongs to (org picker after login).
CREATE FUNCTION orgs_for_user(p_user uuid)
RETURNS TABLE (org_id uuid, slug text, name text, role text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT o.id, o.slug, o.name, m.role
  FROM memberships m JOIN orgs o ON o.id = m.org_id
  WHERE m.user_id = p_user AND m.active AND o.deleted_at IS NULL
$$;

-- Users: find or create by email (login, invites, SCIM). Returns only the id.
CREATE FUNCTION ensure_user(p_email text, p_name text) RETURNS uuid
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  INSERT INTO users (email, name) VALUES (lower(p_email), coalesce(p_name, ''))
  ON CONFLICT (email) DO UPDATE SET email = EXCLUDED.email
  RETURNING id
$$;

-- Billing webhooks (Stripe, Marketplace) arrive with a provider customer id.
CREATE FUNCTION org_for_billing_ref(p_provider text, p_ref text) RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT org_id FROM billing_accounts WHERE provider = p_provider AND customer_ref = p_ref
$$;

-- Worker: list live orgs, then do per-org work inside InTenant.
CREATE FUNCTION live_org_ids() RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT id FROM orgs WHERE deleted_at IS NULL ORDER BY id
$$;

-- Worker: claim pending outbox rows across orgs. Each row carries its org_id;
-- the handler then works inside that org's tenant transaction.
CREATE FUNCTION outbox_claim(p_limit integer, p_lease interval)
RETURNS TABLE (id bigint, org_id uuid, topic text, payload jsonb, attempts integer)
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  UPDATE outbox o SET available_at = now() + p_lease, attempts = o.attempts + 1
  WHERE o.id IN (
    SELECT id FROM outbox
    WHERE done_at IS NULL AND available_at <= now()
    ORDER BY id LIMIT least(p_limit, 1000)
    FOR UPDATE SKIP LOCKED)
  RETURNING o.id, o.org_id, o.topic, o.payload, o.attempts
$$;

CREATE FUNCTION outbox_done(p_id bigint) RETURNS void
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  UPDATE outbox SET done_at = now() WHERE id = p_id
$$;

-- Worker: monthly partitions for report_summaries and node_actions.
CREATE FUNCTION ensure_month_partitions(p_month date) RETURNS void
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
  t text;
  lo date := date_trunc('month', p_month)::date;
  hi date := (date_trunc('month', p_month) + interval '1 month')::date;
BEGIN
  FOREACH t IN ARRAY ARRAY['report_summaries', 'node_actions'] LOOP
    EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                   t || '_' || to_char(lo, 'YYYYMM'), t, lo, hi);
  END LOOP;
END $$;

-- Worker: drop monthly partitions that end before p_before (plan retention).
CREATE FUNCTION drop_month_partitions_before(p_before date) RETURNS integer
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE r record; n integer := 0;
BEGIN
  FOR r IN
    SELECT c.relname FROM pg_inherits i
    JOIN pg_class c ON c.oid = i.inhrelid
    JOIN pg_class p ON p.oid = i.inhparent
    WHERE p.relname IN ('report_summaries', 'node_actions')
      AND c.relname ~ '_[0-9]{6}$'
      AND to_date(right(c.relname, 6), 'YYYYMM') + interval '1 month' <= p_before
  LOOP
    EXECUTE format('DROP TABLE %I', r.relname);
    n := n + 1;
  END LOOP;
  RETURN n;
END $$;

REVOKE ALL ON FUNCTION auth_node_token(text), auth_api_key(text), auth_scim_token(text),
  auth_session(bytea), sso_for_domain(text), org_id_for_slug(text), orgs_for_user(uuid),
  ensure_user(text, text), org_for_billing_ref(text, text), live_org_ids(),
  outbox_claim(integer, interval), outbox_done(bigint), ensure_month_partitions(date),
  drop_month_partitions_before(date) FROM PUBLIC;
-- api and ingest: authentication and billing-webhook lookups only.
GRANT EXECUTE ON FUNCTION auth_node_token(text), auth_api_key(text), auth_scim_token(text),
  auth_session(bytea), sso_for_domain(text), org_id_for_slug(text), orgs_for_user(uuid),
  ensure_user(text, text), org_for_billing_ref(text, text) TO niceday_app;
-- worker only: these read or change every org's rows (outbox payloads) or drop
-- partitions, so an injection in the internet-facing api/ingest cannot reach them.
GRANT EXECUTE ON FUNCTION live_org_ids(), outbox_claim(integer, interval),
  outbox_done(bigint), ensure_month_partitions(date),
  drop_month_partitions_before(date) TO niceday_worker;
