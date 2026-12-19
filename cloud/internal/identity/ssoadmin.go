// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/safehttp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/saml"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

// ---------------------------------------------------------------- SSO settings

func (s *Service) ssoSettings(ctx context.Context, tx store.Tx) (map[string]any, error) {
	org := string(tx.Org())
	out := map[string]any{}
	var id, kind, raw string
	var enabled bool
	var jit *string
	err := tx.QueryRow(ctx, `SELECT id::text, kind, enabled, config::text, jit_role FROM sso_connections WHERE org_id = $1
		ORDER BY created_at DESC LIMIT 1`, org).Scan(&id, &kind, &enabled, &raw, &jit)
	if err != nil && !isNoRows(err) {
		return nil, err
	}
	if err == nil {
		var cfg connConfig
		json.Unmarshal([]byte(raw), &cfg)
		c := map[string]any{"id": id, "kind": kind, "enabled": enabled}
		if jit != nil {
			c["jit_role"] = *jit
		}
		gr, err := groupRoles(ctx, tx)
		if err != nil {
			return nil, err
		}
		c["group_roles"] = gr
		if kind == "oidc" {
			c["oidc"] = map[string]string{"issuer": cfg.Issuer, "client_id": cfg.ClientID,
				"redirect_uri": s.cfg.PublicURL + "/auth/oidc/" + id + "/callback"}
		} else {
			c["saml"] = map[string]string{"sp_entity_id": saml.EntityID(s.cfg.PublicURL, id),
				"acs_url": saml.ACSURL(s.cfg.PublicURL, id), "metadata_url": saml.EntityID(s.cfg.PublicURL, id)}
		}
		out["connection"] = c
	}
	doms, err := domains(ctx, tx)
	if err != nil {
		return nil, err
	}
	out["domains"] = doms
	var scim, enforced bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scim_tokens WHERE org_id = $1 AND revoked_at IS NULL
		AND (expires_at IS NULL OR expires_at > now())), (SELECT sso_enforced FROM orgs WHERE id = $1)`, org).Scan(&scim, &enforced); err != nil {
		return nil, err
	}
	out["scim_enabled"], out["sso_enforced"] = scim, enforced
	return out, nil
}

// groupRoles is the org's IdP/SCIM group -> role mapping (C-5).
func groupRoles(ctx context.Context, tx store.Tx) (map[string]string, error) {
	out := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT group_id, role FROM scim_group_roles WHERE org_id = $1`, string(tx.Org()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g, r string
		if err := rows.Scan(&g, &r); err != nil {
			return nil, err
		}
		out[g] = r
	}
	return out, rows.Err()
}

func (s *Service) handleSSOGet(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	var out map[string]any
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		out, err = s.ssoSettings(ctx, tx)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type ssoInput struct {
	Kind string `json:"kind"`
	OIDC *struct {
		Issuer       string `json:"issuer"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	} `json:"oidc"`
	SAML *struct {
		MetadataURL string `json:"idp_metadata_url"`
		MetadataXML string `json:"idp_metadata_xml"`
	} `json:"saml"`
	JITRole     optRole           `json:"jit_role"`
	GroupRoles  map[string]string `json:"group_roles"`
	Enabled     *bool             `json:"enabled"`
	SSOEnforced *bool             `json:"sso_enforced"`
}

// optRole tells an omitted jit_role (keep) from an explicit null (clear).
type optRole struct {
	Set bool
	V   *string
}

func (o *optRole) UnmarshalJSON(b []byte) error {
	o.Set = true
	return json.Unmarshal(b, &o.V)
}

// handleSSOPut creates or replaces the org's single SSO connection. It is the
// only way to set orgs.sso_enforced, which needs an enabled connection and a
// verified domain. The OIDC issuer is checked by discovery and the SAML
// metadata parsed before anything is stored; the client secret is stored
// KMS-encrypted, bound to org and connection id.
func (s *Service) handleSSOPut(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	var in ssoInput
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	ctx := r.Context()
	cfg := connConfig{}
	var secret string
	keep := false // C-4: fields left out keep their stored value
	switch {
	case (in.Kind == "oidc" && in.OIDC == nil) || (in.Kind == "saml" && in.SAML == nil):
		keep = true
	case in.Kind == "oidc" && in.OIDC != nil:
		cfg.Issuer, cfg.ClientID, secret = strings.TrimRight(in.OIDC.Issuer, "/"), in.OIDC.ClientID, in.OIDC.ClientSecret
		if !safehttp.HTTPSOnly(cfg.Issuer) || cfg.ClientID == "" || len(cfg.ClientID) > 256 || len(secret) > 1024 {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", "oidc.issuer (https) and oidc.client_id are required")
			return
		}
		if _, err := s.rp.Provider(ctx, cfg.Issuer); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", "OIDC discovery failed for that issuer")
			return
		}
	case in.Kind == "saml" && in.SAML != nil:
		xml := in.SAML.MetadataXML
		if xml == "" && in.SAML.MetadataURL != "" {
			var err error
			if xml, err = s.fetchMetadata(ctx, in.SAML.MetadataURL); err != nil {
				writeErr(w, http.StatusUnprocessableEntity, "invalid", "could not fetch idp_metadata_url (https, public address, < 1 MiB)")
				return
			}
			cfg.IDPMetadataURL = in.SAML.MetadataURL
		}
		if _, err := saml.ParseIDPMetadata([]byte(xml)); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", "invalid SAML IdP metadata")
			return
		}
		cfg.IDPMetadataXML = xml
	default:
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "kind oidc with oidc, or kind saml with saml")
		return
	}
	if in.JITRole.V != nil && *in.JITRole.V != "viewer" && *in.JITRole.V != "auditor" {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "jit_role must be viewer, auditor or null")
		return
	}
	for g, role := range in.GroupRoles {
		if (role != "admin" && role != "viewer" && role != "auditor") || g == "" || len(g) > 256 {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", "group_roles values must be admin, viewer or auditor")
			return
		}
	}
	cfgJSON, _ := json.Marshal(cfg)
	msg := ""
	var out map[string]any
	err := s.db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		org := string(p.Org)
		if _, err := tx.Exec(ctx, `DELETE FROM sso_connections WHERE org_id = $1 AND kind <> $2`, org, in.Kind); err != nil {
			return err
		}
		var id, oldCfg string
		var enabled bool
		var ct []byte
		var jit *string
		err := tx.QueryRow(ctx, `SELECT id::text, enabled, secret_ciphertext, config::text, jit_role FROM sso_connections WHERE org_id = $1 AND kind = $2`,
			org, in.Kind).Scan(&id, &enabled, &ct, &oldCfg, &jit)
		isNew := isNoRows(err)
		if err != nil && !isNew {
			return err
		}
		if isNew {
			id = newUUID()
		}
		if keep {
			if isNew {
				msg = "kind oidc with oidc, or kind saml with saml"
				return errInvalid
			}
			cfgJSON = []byte(oldCfg)
			json.Unmarshal(cfgJSON, &cfg)
		}
		if in.JITRole.Set {
			jit = in.JITRole.V
		}
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		if in.Kind == "oidc" && secret != "" {
			if ct, err = s.kms.Encrypt(ctx, []byte(secret), secretAAD(p.Org, id)); err != nil {
				return errors.New("identity: encrypt sso client secret failed")
			}
		}
		if in.Kind == "oidc" && len(ct) == 0 {
			msg = "oidc.client_secret is required"
			return errInvalid
		}
		if in.Kind == "saml" {
			ct = nil
		}
		if isNew {
			_, err = tx.Exec(ctx, `INSERT INTO sso_connections (id, org_id, kind, config, secret_ciphertext, jit_role, enabled)
				VALUES ($1::uuid, $2, $3, $4::jsonb, $5, $6, $7)`, id, org, in.Kind, string(cfgJSON), ct, jit, enabled)
		} else {
			_, err = tx.Exec(ctx, `UPDATE sso_connections SET config = $3::jsonb, secret_ciphertext = $4, jit_role = $5, enabled = $6
				WHERE org_id = $1 AND id = $2::uuid`, org, id, string(cfgJSON), ct, jit, enabled)
		}
		if err != nil {
			return err
		}
		if in.GroupRoles != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM scim_group_roles WHERE org_id = $1`, org); err != nil {
				return err
			}
			for g, role := range in.GroupRoles {
				if _, err := tx.Exec(ctx, `INSERT INTO scim_group_roles (org_id, group_id, role) VALUES ($1, $2, $3)`, org, g, role); err != nil {
					return err
				}
			}
			// A changed mapping applies now, not at each member's next group
			// change: removing an admin mapping must remove the admin role.
			if err := s.recomputeRoles(ctx, tx, r, `SELECT DISTINCT user_id::text FROM scim_group_members WHERE org_id = $1`); err != nil {
				return err
			}
		}
		var enforced bool
		if err := tx.QueryRow(ctx, `SELECT sso_enforced FROM orgs WHERE id = $1`, org).Scan(&enforced); err != nil {
			return err
		}
		if in.SSOEnforced != nil {
			enforced = *in.SSOEnforced
		}
		if enforced {
			var verified bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_domains WHERE org_id = $1 AND verified_at IS NOT NULL)`, org).Scan(&verified); err != nil {
				return err
			}
			if !enabled || !verified {
				msg = "sso_enforced needs an enabled connection and a verified domain"
				return errInvalid
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE orgs SET sso_enforced = $2 WHERE id = $1`, org, enforced); err != nil {
			return err
		}
		data := map[string]any{"kind": in.Kind, "enabled": enabled, "sso_enforced": enforced, "jit_role": jit,
			"issuer": cfg.Issuer, "client_id": cfg.ClientID, "secret_changed": secret != "", "group_roles": in.GroupRoles}
		if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "sso.update", "sso_connection", id, data)); err != nil {
			return err
		}
		out, err = s.ssoSettings(ctx, tx)
		return err
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) fetchMetadata(ctx context.Context, u string) (string, error) {
	if !safehttp.HTTPSOnly(u) {
		return "", errors.New("not https")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.idp.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("status")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return "", errors.New("too large")
	}
	return string(b), nil
}

func (s *Service) handleSSODelete(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		org := string(p.Org)
		if _, err := tx.Exec(ctx, `DELETE FROM sso_connections WHERE org_id = $1`, org); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE orgs SET sso_enforced = false WHERE id = $1`, org); err != nil {
			return err
		}
		_, err := s.audit.Append(ctx, tx, event(r, actor(p), "sso.delete", "org", org, map[string]any{"sso_enforced": false}))
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- domains

const txtPrefix = "_niceday-verify."

type domainJSON struct {
	Domain   string `json:"domain"`
	TXTName  string `json:"txt_name"`
	TXTValue string `json:"txt_value"`
	Verified bool   `json:"verified"`
}

func domains(ctx context.Context, tx store.Tx) ([]domainJSON, error) {
	rows, err := tx.Query(ctx, `SELECT domain, verify_token, verified_at IS NOT NULL FROM org_domains WHERE org_id = $1 ORDER BY domain`, string(tx.Org()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domainJSON{}
	for rows.Next() {
		var d, tok string
		var v bool
		if err := rows.Scan(&d, &tok, &v); err != nil {
			return nil, err
		}
		out = append(out, domainJSON{Domain: d, TXTName: txtPrefix + d, TXTValue: "niceday-verify=" + tok, Verified: v})
	}
	return out, rows.Err()
}

func (s *Service) handleDomainAdd(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	var in struct {
		Domain string `json:"domain"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Domain)), ".")
	if len(d) > 253 || !domainRe.MatchString(d) {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "domain")
		return
	}
	var out domainJSON
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		n, err := tx.Exec(ctx, `INSERT INTO org_domains (org_id, domain, verify_token) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			string(p.Org), d, session.NewSecret().Reveal())
		if err != nil {
			return err
		}
		if n == 1 {
			if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "domain.add", "domain", d, nil)); err != nil {
				return err
			}
		}
		all, err := domains(ctx, tx)
		for _, x := range all {
			if x.Domain == d {
				out = x
			}
		}
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// handleDomainVerify checks the TXT record. A domain can be verified by one
// org only (unique index); a second org gets 409 even with a valid record.
func (s *Service) handleDomainVerify(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	d := strings.ToLower(r.PathValue("domain"))
	if !domainRe.MatchString(d) {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	var tok string
	var verified bool
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT verify_token, verified_at IS NOT NULL FROM org_domains WHERE org_id = $1 AND domain = $2`,
			string(p.Org), d).Scan(&tok, &verified)
	})
	if isNoRows(err) {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !verified {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		recs, _ := s.cfg.Resolver.LookupTXT(ctx, txtPrefix+d)
		cancel()
		for _, rec := range recs {
			if strings.TrimSpace(rec) == "niceday-verify="+tok {
				verified = true
			}
		}
	}
	msg := ""
	var out domainJSON
	err = s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		if verified {
			n, err := tx.Exec(ctx, `UPDATE org_domains SET verified_at = now() WHERE org_id = $1 AND domain = $2 AND verified_at IS NULL`, string(p.Org), d)
			if sqlState(err) == uniqueViolation {
				msg = "this domain is verified by another org"
				return errConflict
			}
			if err != nil {
				return err
			}
			if n == 1 {
				if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "domain.verify", "domain", d, nil)); err != nil {
					return err
				}
			}
		}
		out = domainJSON{Domain: d, TXTName: txtPrefix + d, TXTValue: "niceday-verify=" + tok, Verified: verified}
		return nil
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------- SCIM tokens

func (s *Service) handleSCIMTokenCreate(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageSSO, "") {
		forbid(w)
		return
	}
	var in struct {
		Grace *int `json:"grace_seconds"`
	}
	if r.ContentLength != 0 {
		if err := decode(w, r, &in); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
			return
		}
	}
	grace := 0
	if in.Grace != nil {
		grace = *in.Grace
	}
	if grace < 0 || grace > 86400 {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "grace_seconds must be 0..86400")
		return
	}
	tok, id, hash := tokens.New(tokens.SCIM)
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		org := string(p.Org)
		if _, err := tx.Exec(ctx, `UPDATE scim_tokens SET expires_at = least(coalesce(expires_at, 'infinity'), now() + make_interval(secs => $2))
			WHERE org_id = $1 AND revoked_at IS NULL`, org, grace); err != nil {
			return err
		}
		var by *string
		if p.Kind == KindUser {
			by = &p.ID
		}
		if _, err := tx.Exec(ctx, `INSERT INTO scim_tokens (id, org_id, sha256, created_by) VALUES ($1, $2, $3, $4::uuid)`,
			id, org, hash[:], by); err != nil {
			return err
		}
		_, err := s.audit.Append(ctx, tx, event(r, actor(p), "scim_token.create", "scim_token", id, map[string]any{"grace_seconds": grace}))
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"token": tok.Reveal(), "scim_base_url": s.cfg.PublicURL + "/scim/v2"})
}
