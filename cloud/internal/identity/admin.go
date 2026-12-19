// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

var (
	errNotFound  = errors.New("not found")
	errForbidden = errors.New("forbidden")
	errInvalid   = errors.New("invalid")
)

// txErr maps the sentinel errors of a tenant transaction to responses.
func (s *Service) txErr(w http.ResponseWriter, r *http.Request, err error, msg string) {
	switch {
	case errors.Is(err, errNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "")
	case errors.Is(err, errForbidden):
		writeErr(w, http.StatusForbidden, "forbidden", msg)
	case errors.Is(err, errConflict):
		writeErr(w, http.StatusConflict, "conflict", msg)
	case errors.Is(err, errInvalid):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", msg)
	default:
		s.fail(w, r, err)
	}
}

func principal(r *http.Request) Principal { p, _ := From(r.Context()); return p }

func forbid(w http.ResponseWriter) { writeErr(w, http.StatusForbidden, "forbidden", "") }

// page parses ?cursor=&limit= (limit 1..200, default 50).
func page(r *http.Request) (cursor string, limit int, ok bool) {
	limit = 50
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 200 {
			return "", 0, false
		}
		limit = n
	}
	if c := r.URL.Query().Get("cursor"); c != "" {
		b, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil || len(b) > 300 {
			return "", 0, false
		}
		cursor = string(b)
	}
	return cursor, limit, true
}

func nextCursor(last string) string { return base64.RawURLEncoding.EncodeToString([]byte(last)) }

// ---------------------------------------------------------------- /api/v1/me

// handleMe answers for console sessions. API keys get 403: a key has no user,
// and the Me schema requires one (decision recorded in CONTRACT-ISSUES.md).
func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if p.Kind != KindUser {
		writeErr(w, http.StatusForbidden, "forbidden", "/api/v1/me is for console sessions; an API key has no user")
		return
	}
	me, err := s.me(r.Context(), p.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	me["csrf"] = p.CSRF
	writeJSON(w, http.StatusOK, me)
}

type fleetRole struct {
	Fleet string `json:"fleet"`
	Role  string `json:"role"`
}

// me builds the Me schema for user in the org in ctx.
func (s *Service) me(ctx context.Context, user string) (map[string]any, error) {
	org, err := tenant.Org(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	err = s.db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		var id, email, name, role string
		if err := tx.QueryRow(ctx, `SELECT u.id::text, u.email, u.name, m.role FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.org_id = $1 AND m.user_id = $2::uuid AND m.active`, string(org), user).Scan(&id, &email, &name, &role); err != nil {
			return err
		}
		o, err := orgJSON(ctx, tx, s.cfg.IngestURL)
		if err != nil {
			return err
		}
		frs, err := fleetRoles(ctx, tx, user)
		if err != nil {
			return err
		}
		out["user"] = map[string]string{"id": id, "email": email, "name": name}
		out["org"] = o
		out["role"] = role
		out["fleet_roles"] = frs
		return nil
	})
	if err != nil {
		return nil, err
	}
	orgs := []map[string]string{}
	err = s.db.System(ctx, "orgs_for_user", func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT slug, name, role FROM orgs_for_user($1::uuid) ORDER BY slug`, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var slug, name, role string
			if err := rows.Scan(&slug, &name, &role); err != nil {
				return err
			}
			orgs = append(orgs, map[string]string{"slug": slug, "name": name, "role": role})
		}
		return rows.Err()
	})
	out["orgs"] = orgs
	return out, err
}

func orgJSON(ctx context.Context, tx store.Tx, ingest string) (map[string]any, error) {
	var id, slug, name, region, plan, pathMode string
	var force, enforced bool
	var ret int
	if err := tx.QueryRow(ctx, `SELECT id::text, slug, name, region, plan, force_observe, path_mode, sso_enforced, audit_retention_days
		FROM orgs WHERE id = $1`, string(tx.Org())).Scan(&id, &slug, &name, &region, &plan, &force, &pathMode, &enforced, &ret); err != nil {
		return nil, err
	}
	o := map[string]any{"id": id, "slug": slug, "name": name, "region": region, "plan": plan, "force_observe": force,
		"path_mode": pathMode, "sso_enforced": enforced, "audit_retention_days": ret}
	if ingest != "" {
		o["ingest_url"] = ingest
	}
	return o, nil
}

func fleetRoles(ctx context.Context, tx store.Tx, user string) ([]fleetRole, error) {
	rows, err := tx.Query(ctx, `SELECT f.slug, b.role FROM fleet_role_bindings b JOIN fleets f ON f.org_id = b.org_id AND f.id = b.fleet_id
		WHERE b.org_id = $1 AND b.user_id = $2::uuid AND f.deleted_at IS NULL ORDER BY f.slug`, string(tx.Org()), user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []fleetRole{}
	for rows.Next() {
		var fr fleetRole
		if err := rows.Scan(&fr.Fleet, &fr.Role); err != nil {
			return nil, err
		}
		out = append(out, fr)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- members

type memberJSON struct {
	UserID     string      `json:"user_id"`
	Email      string      `json:"email"`
	Name       string      `json:"name"`
	Role       string      `json:"role"`
	Source     string      `json:"source"`
	Active     bool        `json:"active"`
	FleetRoles []fleetRole `json:"fleet_roles"`
}

func loadMember(ctx context.Context, tx store.Tx, user string) (memberJSON, error) {
	var m memberJSON
	err := tx.QueryRow(ctx, `SELECT u.id::text, u.email, u.name, m.role, m.source, m.active FROM memberships m
		JOIN users u ON u.id = m.user_id WHERE m.org_id = $1 AND m.user_id = $2::uuid`, string(tx.Org()), user).
		Scan(&m.UserID, &m.Email, &m.Name, &m.Role, &m.Source, &m.Active)
	if isNoRows(err) {
		return m, errNotFound
	}
	if err != nil {
		return m, err
	}
	m.FleetRoles, err = fleetRoles(ctx, tx, user)
	return m, err
}

// Members are listed to those who manage them and to auditors (access
// reviews). Both checks go through rbac.Allowed via Principal.Can.
func (s *Service) handleMembersList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageMembers, "") && !p.Can(rbac.ReadAudit, "") {
		forbid(w)
		return
	}
	cursor, limit, ok := page(r)
	if !ok {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "cursor or limit")
		return
	}
	var items []memberJSON
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.id::text FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.org_id = $1 AND u.email > $2 ORDER BY u.email LIMIT $3`, string(p.Org), cursor, limit+1)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			m, err := loadMember(ctx, tx, id)
			if err != nil {
				return err
			}
			items = append(items, m)
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{}
	if len(items) > limit {
		items = items[:limit]
		out["next_cursor"] = nextCursor(items[limit-1].Email)
	}
	if items == nil {
		items = []memberJSON{}
	}
	out["items"] = items
	writeJSON(w, http.StatusOK, out)
}

// ownerCount counts active owners and locks their rows until the transaction
// ends, so two concurrent demotions or removals cannot both see "two owners"
// and leave none.
func ownerCount(ctx context.Context, tx store.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM memberships
		WHERE org_id = $1 AND role = 'owner' AND active FOR UPDATE) o`, string(tx.Org())).Scan(&n)
	return n, err
}

func (s *Service) handleMemberPatch(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageMembers, "") {
		forbid(w)
		return
	}
	user := r.PathValue("user")
	if !uuidRe.MatchString(user) {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	var in struct {
		Role       *string      `json:"role"`
		FleetRoles *[]fleetRole `json:"fleet_roles"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	var out memberJSON
	msg := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		m, err := loadMember(ctx, tx, user)
		if err != nil {
			return err
		}
		// An admin cannot change an owner; nobody grants above their own role.
		if rbac.Role(m.Role) == rbac.Owner && p.Role != rbac.Owner {
			msg = "only an owner can change an owner"
			return errForbidden
		}
		data := map[string]any{}
		if in.Role != nil && *in.Role != m.Role {
			target := rbac.Role(*in.Role)
			switch target {
			case rbac.Owner, rbac.Admin, rbac.Viewer, rbac.Auditor, rbac.Member:
			default:
				msg = "role"
				return errInvalid
			}
			if m.Source == "scim" {
				msg = "role of a SCIM-managed member is set in the identity provider"
				return errConflict
			}
			if target != rbac.Member && !rbac.CanGrant(p.Role, target) {
				msg = "cannot grant a role above your own"
				return errForbidden
			}
			if rbac.Role(m.Role) == rbac.Owner {
				n, err := ownerCount(ctx, tx)
				if err != nil {
					return err
				}
				if n <= 1 {
					msg = "the last owner cannot be demoted"
					return errConflict
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE memberships SET role = $3 WHERE org_id = $1 AND user_id = $2::uuid`,
				string(p.Org), user, string(target)); err != nil {
				return err
			}
			data["role"] = map[string]string{"from": m.Role, "to": string(target)}
		}
		if in.FleetRoles != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM fleet_role_bindings WHERE org_id = $1 AND user_id = $2::uuid`, string(p.Org), user); err != nil {
				return err
			}
			for _, fr := range *in.FleetRoles {
				role := rbac.Role(fr.Role)
				if (role != rbac.Admin && role != rbac.Viewer) || !fleetSlugRe.MatchString(fr.Fleet) {
					msg = "fleet_roles"
					return errInvalid
				}
				if !rbac.CanGrant(p.Role, role) {
					msg = "cannot grant a role above your own"
					return errForbidden
				}
				n, err := tx.Exec(ctx, `INSERT INTO fleet_role_bindings (org_id, user_id, fleet_id, role)
					SELECT $1, $2::uuid, f.id, $4 FROM fleets f WHERE f.org_id = $1 AND f.slug = $3 AND f.deleted_at IS NULL
					ON CONFLICT (org_id, user_id, fleet_id) DO UPDATE SET role = EXCLUDED.role`, string(p.Org), user, fr.Fleet, string(role))
				if err != nil {
					return err
				}
				if n == 0 {
					msg = "unknown fleet " + fr.Fleet
					return errInvalid
				}
			}
			data["fleet_roles"] = *in.FleetRoles
		}
		if len(data) > 0 {
			if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "member.update", "user", user, data)); err != nil {
				return err
			}
		}
		out, err = loadMember(ctx, tx, user)
		return err
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleMemberDelete(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageMembers, "") {
		forbid(w)
		return
	}
	user := r.PathValue("user")
	if !uuidRe.MatchString(user) {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	msg := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		m, err := loadMember(ctx, tx, user)
		if err != nil {
			return err
		}
		if rbac.Role(m.Role) == rbac.Owner {
			if p.Role != rbac.Owner {
				msg = "only an owner can remove an owner"
				return errForbidden
			}
			n, err := ownerCount(ctx, tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				msg = "the last owner cannot be removed"
				return errConflict
			}
		}
		if err := removeMember(ctx, tx, user); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "member.remove", "user", user, map[string]any{"email": m.Email, "role": m.Role}))
		return err
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeMember deletes a membership, its fleet bindings and SCIM group
// memberships, and revokes the user's sessions in this org.
func removeMember(ctx context.Context, tx store.Tx, user string) error {
	org := string(tx.Org())
	if err := revokeUserSessions(ctx, tx, user); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM fleet_role_bindings WHERE org_id = $1 AND user_id = $2::uuid`,
		`DELETE FROM scim_group_members WHERE org_id = $1 AND user_id = $2::uuid`,
		`DELETE FROM memberships WHERE org_id = $1 AND user_id = $2::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, org, user); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) handleInvite(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageMembers, "") {
		forbid(w)
		return
	}
	var in struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	email, ok := normEmail(in.Email)
	role := rbac.Role(in.Role)
	switch role {
	case rbac.Owner, rbac.Admin, rbac.Viewer, rbac.Auditor, rbac.Member:
	default:
		ok = false
	}
	if !ok {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "email or role")
		return
	}
	if role != rbac.Member && !rbac.CanGrant(p.Role, role) {
		writeErr(w, http.StatusForbidden, "forbidden", "cannot grant a role above your own")
		return
	}
	msg := ""
	var enforced bool
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var uid string
		if err := tx.QueryRow(ctx, `SELECT ensure_user($1, '')::text`, email).Scan(&uid); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role, source) VALUES ($1, $2::uuid, $3, 'invite')
			ON CONFLICT (org_id, user_id) DO NOTHING`, string(p.Org), uid, string(role))
		if err != nil {
			return err
		}
		if n == 0 {
			msg = "already a member"
			return errConflict
		}
		if err := tx.QueryRow(ctx, `SELECT sso_enforced FROM orgs WHERE id = $1`, string(p.Org)).Scan(&enforced); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "member.invite", "user", uid, map[string]any{"email": email, "role": string(role)}))
		return err
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	// With enforced SSO the invitee signs in through the IdP; no link.
	if !enforced || role == rbac.Owner {
		if err := s.sendLoginLink(r.Context(), email, p.Org, enforced); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]string{"email": email, "role": string(role)})
}

// ---------------------------------------------------------------- API keys

type keyJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	Fleet      string     `json:"fleet,omitempty"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Secret     string     `json:"secret,omitempty"`
}

const keyCols = `k.id, k.name, k.role, coalesce(f.slug, ''), k.created_by, k.created_at, k.expires_at, k.last_used_at`

func scanKey(row interface{ Scan(...any) error }) (keyJSON, error) {
	var k keyJSON
	err := row.Scan(&k.ID, &k.Name, &k.Role, &k.Fleet, &k.CreatedBy, &k.CreatedAt, &k.ExpiresAt, &k.LastUsedAt)
	return k, err
}

func (s *Service) handleKeysList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageKeys, "") {
		forbid(w)
		return
	}
	cursor, limit, ok := page(r)
	if !ok {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "cursor or limit")
		return
	}
	items := []keyJSON{}
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+keyCols+` FROM api_keys k LEFT JOIN fleets f ON f.org_id = k.org_id AND f.id = k.fleet_id
			WHERE k.org_id = $1 AND k.revoked_at IS NULL AND k.expires_at > now() AND k.id > $2 ORDER BY k.id LIMIT $3`,
			string(p.Org), cursor, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			k, err := scanKey(rows)
			if err != nil {
				return err
			}
			items = append(items, k)
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{}
	if len(items) > limit {
		items = items[:limit]
		out["next_cursor"] = nextCursor(items[limit-1].ID)
	}
	out["items"] = items
	writeJSON(w, http.StatusOK, out)
}

// handleKeyCreate: keys always expire (1 h .. 1 y), hold admin, viewer,
// auditor or enroller (fleet-scoped), never more than the creator's role, and
// the secret is returned once; only its SHA-256 is stored.
func (s *Service) handleKeyCreate(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageKeys, "") {
		forbid(w)
		return
	}
	var in struct {
		Name      string `json:"name"`
		Role      string `json:"role"`
		Fleet     string `json:"fleet"`
		ExpiresIn *int   `json:"expires_in_seconds"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	role := rbac.Role(in.Role)
	name := strings.TrimSpace(in.Name)
	switch {
	case name == "" || len(name) > 100:
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "name")
		return
	case !rbac.KeyRole(role):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "role must be admin, viewer, auditor or enroller")
		return
	case in.ExpiresIn == nil || *in.ExpiresIn < 3600 || *in.ExpiresIn > 31536000:
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "expires_in_seconds must be 3600..31536000")
		return
	case role == rbac.Enroller && in.Fleet == "":
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "enroller keys need a fleet")
		return
	case !rbac.CanGrant(p.Role, role):
		writeErr(w, http.StatusForbidden, "forbidden", "cannot create a key above your own role")
		return
	}
	tok, id, hash := tokens.New(tokens.APIKey)
	var k keyJSON
	msg := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var fleet *string
		if in.Fleet != "" {
			var f string
			err := tx.QueryRow(ctx, `SELECT id::text FROM fleets WHERE org_id = $1 AND slug = $2 AND deleted_at IS NULL`, string(p.Org), in.Fleet).Scan(&f)
			if isNoRows(err) {
				msg = "unknown fleet"
				return errInvalid
			}
			if err != nil {
				return err
			}
			fleet = &f
		}
		// A key that creates a key cannot extend its own lifetime through it.
		if p.Kind == KindAPIKey {
			var longer bool
			if err := tx.QueryRow(ctx, `SELECT now() + make_interval(secs => $3) > expires_at FROM api_keys WHERE org_id = $1 AND id = $2`,
				string(p.Org), p.ID, *in.ExpiresIn).Scan(&longer); err != nil {
				return err
			}
			if longer {
				msg = "a key cannot create a key that outlives it"
				return errInvalid
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO api_keys (id, org_id, fleet_id, name, role, sha256, created_by, expires_at)
			VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, now() + make_interval(secs => $8))`,
			id, string(p.Org), fleet, name, string(role), hash[:], p.Label, *in.ExpiresIn); err != nil {
			return err
		}
		var err error
		k, err = scanKey(tx.QueryRow(ctx, `SELECT `+keyCols+` FROM api_keys k LEFT JOIN fleets f ON f.org_id = k.org_id AND f.id = k.fleet_id
			WHERE k.org_id = $1 AND k.id = $2`, string(p.Org), id))
		if err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "api_key.create", "api_key", id,
			map[string]any{"name": name, "role": string(role), "fleet": in.Fleet, "expires_at": k.ExpiresAt}))
		return err
	})
	if err != nil {
		s.txErr(w, r, err, msg)
		return
	}
	k.Secret = tok.Reveal()
	writeJSON(w, http.StatusCreated, k)
}

func (s *Service) handleKeyRevoke(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.Can(rbac.ManageKeys, "") {
		forbid(w)
		return
	}
	id := r.PathValue("key")
	if !keyIDRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var role string
		err := tx.QueryRow(ctx, `UPDATE api_keys SET revoked_at = now() WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL RETURNING role`,
			string(p.Org), id).Scan(&role)
		if isNoRows(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "api_key.revoke", "api_key", id, map[string]any{"role": role}))
		return err
	})
	if err != nil {
		s.txErr(w, r, err, "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
