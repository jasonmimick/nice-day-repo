-- 202612190400_d_identity: identity tables and lookups (builder D).
--
--   magic_links         single-use login and signup links (hashed). Signup links
--                       have no org yet, so the table has RLS on and no policy:
--                       the app reaches it only through magic_link_create and
--                       magic_link_consume.
--   sso_login_states    pending OIDC (state, nonce, PKCE) and SAML (AuthnRequest
--                       ID) logins; consumed once at the callback.
--   saml_replay         assertion IDs already accepted, until they expire.
--   scim_groups,
--   scim_group_members  SCIM Groups; roles come from scim_group_roles.
--   memberships.scim_id the SCIM resource id of a member. It stays the same
--                       when an IdP email change re-links the membership to
--                       another user row, so the IdP keeps addressing it.
--
-- New lookups (SECURITY DEFINER, minimum data):
--   sso_connection_org(id)  connection id in an SSO URL -> org, kind, enabled
--   user_id_for_email(e)    login by email without creating a user
--   setup_done()            whether any org exists (self-managed /setup)

ALTER TABLE memberships ADD COLUMN scim_id uuid NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE memberships ADD CONSTRAINT memberships_scim_id UNIQUE (org_id, scim_id);

CREATE TABLE magic_links (
  sha256      bytea PRIMARY KEY CHECK (length(sha256) = 32),
  email       text NOT NULL CHECK (email = lower(email)),
  org_id      uuid REFERENCES orgs(id),         -- NULL: signup, or login with no org chosen
  purpose     text NOT NULL CHECK (purpose IN ('login', 'signup')),
  signup      jsonb,                            -- {org_name, org_slug} for purpose signup
  created_at  timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  CHECK (purpose <> 'signup' OR (org_id IS NULL AND signup IS NOT NULL))
);
CREATE INDEX magic_links_email ON magic_links (email, created_at);
-- RLS with no policy: the app login sees and changes nothing directly.
ALTER TABLE magic_links ENABLE ROW LEVEL SECURITY;

CREATE TABLE sso_login_states (
  sha256         bytea PRIMARY KEY CHECK (length(sha256) = 32),  -- of the OIDC state or SAML request ID
  org_id         uuid NOT NULL REFERENCES orgs(id),
  connection_id  uuid NOT NULL REFERENCES sso_connections(id) ON DELETE CASCADE,
  nonce          text NOT NULL DEFAULT '',
  pkce_verifier  text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL DEFAULT now(),
  expires_at     timestamptz NOT NULL
);
CREATE INDEX sso_login_states_expiry ON sso_login_states (org_id, expires_at);

CREATE TABLE saml_replay (
  org_id        uuid NOT NULL REFERENCES orgs(id),
  assertion_id  text NOT NULL CHECK (length(assertion_id) BETWEEN 1 AND 256),
  expires_at    timestamptz NOT NULL,
  PRIMARY KEY (org_id, assertion_id)
);

CREATE TABLE scim_groups (
  org_id        uuid NOT NULL REFERENCES orgs(id),
  id            uuid NOT NULL DEFAULT gen_random_uuid(),
  display_name  text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 256),
  external_id   text,
  created_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, id),
  UNIQUE (org_id, display_name)
);

CREATE TABLE scim_group_members (
  org_id    uuid NOT NULL,
  group_id  uuid NOT NULL,
  user_id   uuid NOT NULL,
  PRIMARY KEY (org_id, group_id, user_id),
  FOREIGN KEY (org_id, group_id) REFERENCES scim_groups(org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships(org_id, user_id) ON DELETE CASCADE
);

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['sso_login_states', 'saml_replay', 'scim_groups', 'scim_group_members'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I USING (org_id = app_org()) WITH CHECK (org_id = app_org())', t);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO niceday_app', t);
  END LOOP;
END $$;

-- Magic links ---------------------------------------------------------------

-- Records a link. Returns false (and records nothing) when the email already has
-- 5 links in the last 15 minutes; the caller answers the same either way.
CREATE FUNCTION magic_link_create(p_sha256 bytea, p_email text, p_org uuid, p_purpose text,
                                  p_signup jsonb, p_ttl interval) RETURNS boolean
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
  IF p_ttl > interval '15 minutes' THEN
    RAISE EXCEPTION 'magic link ttl too long';
  END IF;
  DELETE FROM magic_links WHERE expires_at < now() - interval '1 day';
  IF (SELECT count(*) FROM magic_links
      WHERE email = lower(p_email) AND created_at > now() - interval '15 minutes') >= 5 THEN
    RETURN false;
  END IF;
  INSERT INTO magic_links (sha256, email, org_id, purpose, signup, expires_at)
  VALUES (p_sha256, lower(p_email), p_org, p_purpose, p_signup, now() + p_ttl);
  RETURN true;
END $$;

-- Marks a link used and returns it, once, if it is unexpired.
CREATE FUNCTION magic_link_consume(p_sha256 bytea)
RETURNS TABLE (email text, org_id uuid, purpose text, signup jsonb)
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  UPDATE magic_links m SET used_at = now()
  WHERE m.sha256 = p_sha256 AND m.used_at IS NULL AND m.expires_at > now()
  RETURNING m.email, m.org_id, m.purpose, m.signup
$$;

-- Lookups -------------------------------------------------------------------

CREATE FUNCTION sso_connection_org(p_id uuid)
RETURNS TABLE (org_id uuid, kind text, enabled boolean)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT c.org_id, c.kind, c.enabled
  FROM sso_connections c JOIN orgs o ON o.id = c.org_id
  WHERE c.id = p_id AND o.deleted_at IS NULL
$$;

CREATE FUNCTION user_id_for_email(p_email text) RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT id FROM users WHERE email = lower(p_email)
$$;

CREATE FUNCTION setup_done() RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT EXISTS (SELECT 1 FROM orgs)
$$;

REVOKE ALL ON FUNCTION magic_link_create(bytea, text, uuid, text, jsonb, interval),
  magic_link_consume(bytea), sso_connection_org(uuid), user_id_for_email(text),
  setup_done() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION magic_link_create(bytea, text, uuid, text, jsonb, interval),
  magic_link_consume(bytea), sso_connection_org(uuid), user_id_for_email(text),
  setup_done() TO niceday_app;
