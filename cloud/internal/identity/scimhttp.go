// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/scim"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
)

// SCIM 2.0 subset (RFC 7643/7644): Users (create, get, list with filter
// userName/externalId eq, replace, patch active/userName/externalId, delete)
// and Groups (create, get, list with filter displayName/externalId eq, patch
// members/displayName, delete). The org comes only from the nds_ token. A
// resource id is the membership's scim_id, so ids of other orgs are 404.

var (
	errSCIMConflict = errors.New("scim conflict")
	errSCIMInvalid  = errors.New("scim invalid")
)

func (s *Service) scimHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /scim/v2/Users", s.scimUsersList)
	mux.HandleFunc("POST /scim/v2/Users", s.scimUserCreate)
	mux.HandleFunc("GET /scim/v2/Users/{id}", s.scimUserGet)
	mux.HandleFunc("PUT /scim/v2/Users/{id}", s.scimUserPut)
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", s.scimUserPatch)
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", s.scimUserDelete)
	mux.HandleFunc("GET /scim/v2/Groups", s.scimGroupsList)
	mux.HandleFunc("POST /scim/v2/Groups", s.scimGroupCreate)
	mux.HandleFunc("GET /scim/v2/Groups/{id}", s.scimGroupGet)
	mux.HandleFunc("PATCH /scim/v2/Groups/{id}", s.scimGroupPatch)
	mux.HandleFunc("DELETE /scim/v2/Groups/{id}", s.scimGroupDelete)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok, err := s.authSCIM(r)
		if err != nil {
			s.log.ErrorContext(r.Context(), "scim auth", "err", err.Error())
			scim.Error(w, 500, "", "")
			return
		}
		if !ok {
			scim.Error(w, http.StatusUnauthorized, "", "invalid token")
			return
		}
		mux.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
	})
}

func (s *Service) scimTxErr(w http.ResponseWriter, r *http.Request, err error, detail string) {
	switch {
	case errors.Is(err, errNotFound):
		scim.Error(w, http.StatusNotFound, "", "not found")
	case errors.Is(err, errSCIMConflict):
		scim.Error(w, http.StatusConflict, "uniqueness", detail)
	case errors.Is(err, errSCIMInvalid):
		scim.Error(w, http.StatusBadRequest, "invalidValue", detail)
	default:
		s.log.ErrorContext(r.Context(), "scim", "path", r.URL.Path, "err", err.Error())
		scim.Error(w, http.StatusInternalServerError, "", "")
	}
}

// ---------------------------------------------------------------- users

type scimMember struct {
	scimID, userID, email, name, role, source, ext string
	active                                         bool
}

const memberSelect = `SELECT m.scim_id::text, m.user_id::text, u.email, u.name, m.role, m.source,
	coalesce(m.scim_external_id, ''), m.active FROM memberships m JOIN users u ON u.id = m.user_id`

func scanMember(row interface{ Scan(...any) error }) (scimMember, error) {
	var m scimMember
	err := row.Scan(&m.scimID, &m.userID, &m.email, &m.name, &m.role, &m.source, &m.ext, &m.active)
	return m, err
}

func memberByID(ctx context.Context, tx store.Tx, id string) (scimMember, error) {
	if !uuidRe.MatchString(id) {
		return scimMember{}, errNotFound
	}
	m, err := scanMember(tx.QueryRow(ctx, memberSelect+` WHERE m.org_id = $1 AND m.scim_id = $2::uuid`, string(tx.Org()), id))
	if isNoRows(err) {
		return m, errNotFound
	}
	return m, err
}

func (s *Service) userResource(m scimMember) scim.User {
	active := m.active
	u := scim.User{Schemas: []string{scim.UserSchema}, ID: m.scimID, ExternalID: m.ext, UserName: m.email,
		DisplayName: m.name, Emails: []scim.Email{{Value: m.email, Primary: true, Type: "work"}}, Active: &active,
		Meta: &scim.Meta{ResourceType: "User", Location: s.cfg.PublicURL + "/scim/v2/Users/" + m.scimID}}
	return u
}

func userEmail(u scim.User) (string, bool) {
	if e, ok := normEmail(u.UserName); ok {
		return e, true
	}
	for _, e := range u.Emails {
		if e.Primary {
			return normEmail(e.Value)
		}
	}
	return "", false
}

func (s *Service) scimUsersList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	start, count, ok := scim.Paging(r)
	if !ok {
		scim.Error(w, http.StatusBadRequest, "invalidValue", "startIndex or count")
		return
	}
	where, args := "", []any{string(p.Org)}
	if f := r.URL.Query().Get("filter"); f != "" {
		flt, err := scim.ParseFilter(f, "userName", "externalId")
		if err != nil {
			scim.Error(w, http.StatusBadRequest, "invalidFilter", "only userName eq and externalId eq are supported")
			return
		}
		if flt.Attr == "userName" {
			where, args = ` AND u.email = lower($2)`, append(args, flt.Value)
		} else {
			where, args = ` AND m.scim_external_id = $2`, append(args, flt.Value)
		}
	}
	list := scim.List{Schemas: []string{scim.ListSchema}, StartIndex: start, Resources: []any{}}
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.org_id = $1`+where,
			args...).Scan(&list.TotalResults); err != nil {
			return err
		}
		n := len(args)
		rows, err := tx.Query(ctx, memberSelect+` WHERE m.org_id = $1`+where+` ORDER BY u.email OFFSET $`+itoa(n+1)+` LIMIT $`+itoa(n+2),
			append(args, start-1, count)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := scanMember(rows)
			if err != nil {
				return err
			}
			list.Resources = append(list.Resources, s.userResource(m))
		}
		return rows.Err()
	})
	if err != nil {
		s.scimTxErr(w, r, err, "")
		return
	}
	list.ItemsPerPage = len(list.Resources)
	scim.Write(w, http.StatusOK, list)
}

func itoa(n int) string { return strconv.Itoa(n) }

func (s *Service) scimUserGet(w http.ResponseWriter, r *http.Request) {
	var m scimMember
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		m, err = memberByID(ctx, tx, r.PathValue("id"))
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, "")
		return
	}
	scim.Write(w, http.StatusOK, s.userResource(m))
}

func (s *Service) scimUserCreate(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var u scim.User
	if err := scim.Decode(w, r, &u); err != nil {
		scim.Error(w, http.StatusBadRequest, "invalidSyntax", "")
		return
	}
	email, ok := userEmail(u)
	if !ok || len(u.ExternalID) > 256 {
		scim.Error(w, http.StatusBadRequest, "invalidValue", "userName must be an email address")
		return
	}
	active := u.Active == nil || *u.Active
	var m scimMember
	detail := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var uid string
		if err := tx.QueryRow(ctx, `SELECT ensure_user($1, $2)::text`, email, u.DisplayName).Scan(&uid); err != nil {
			return err
		}
		var ext *string
		if u.ExternalID != "" {
			ext = &u.ExternalID
		}
		n, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role, source, scim_external_id, active)
			VALUES ($1, $2::uuid, 'viewer', 'scim', $3, $4) ON CONFLICT DO NOTHING`, string(p.Org), uid, ext, active)
		if err != nil {
			return err
		}
		if n == 0 {
			detail = "userName or externalId already exists"
			return errSCIMConflict
		}
		if m, err = scanMember(tx.QueryRow(ctx, memberSelect+` WHERE m.org_id = $1 AND m.user_id = $2::uuid`, string(p.Org), uid)); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "scim.user.create", "user", uid,
			map[string]any{"email": email, "active": active, "role": "viewer"}))
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	scim.Write(w, http.StatusCreated, s.userResource(m))
}

// userChange is what a PUT or PATCH asks for.
type userChange struct {
	active *bool
	email  string
	ext    *string
}

func (s *Service) applyUserChange(r *http.Request, id string, c userChange) (scimMember, string, error) {
	p := principal(r)
	var m scimMember
	detail := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		if m, err = memberByID(ctx, tx, id); err != nil {
			return err
		}
		org := string(p.Org)
		if c.email != "" && c.email != m.email {
			// Re-linking an owner would hand the org to whoever owns the new
			// address: a SCIM token must not be able to reach owner.
			if m.role == "owner" {
				detail = "an owner's email cannot be changed through SCIM"
				return errSCIMConflict
			}
			if detail, err = s.relink(ctx, tx, r, m, c.email); err != nil {
				return err
			}
			if m, err = memberByID(ctx, tx, id); err != nil {
				return err
			}
		}
		if c.ext != nil && *c.ext != m.ext {
			var ext *string
			if *c.ext != "" {
				ext = c.ext
			}
			_, err := tx.Exec(ctx, `UPDATE memberships SET scim_external_id = $3 WHERE org_id = $1 AND scim_id = $2::uuid`, org, id, ext)
			if sqlState(err) == uniqueViolation {
				detail = "externalId already exists"
				return errSCIMConflict
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE memberships SET source = 'scim' WHERE org_id = $1 AND scim_id = $2::uuid`, org, id); err != nil {
			return err
		}
		if c.active != nil && *c.active != m.active {
			if !*c.active {
				if err := lastOwnerGuard(ctx, tx, m); err != nil {
					detail = "the last owner cannot be deactivated"
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE memberships SET active = $3 WHERE org_id = $1 AND scim_id = $2::uuid`, org, id, *c.active); err != nil {
				return err
			}
			action := "scim.user.reactivate"
			if !*c.active {
				// Deactivation kills sessions in the same transaction.
				if err := revokeUserSessions(ctx, tx, m.userID); err != nil {
					return err
				}
				action = "scim.user.deactivate"
			}
			if _, err := s.audit.Append(ctx, tx, event(r, actor(p), action, "user", m.userID, map[string]any{"email": m.email})); err != nil {
				return err
			}
		}
		m, err = memberByID(ctx, tx, id)
		return err
	})
	return m, detail, err
}

// lastOwnerGuard stops an IdP from deactivating or deleting the org's last
// active owner, which would leave nobody able to manage SSO or billing.
func lastOwnerGuard(ctx context.Context, tx store.Tx, m scimMember) error {
	if m.role != "owner" || !m.active {
		return nil
	}
	n, err := ownerCount(ctx, tx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return errSCIMConflict
	}
	return nil
}

// relink handles an IdP email change. users rows are shared across orgs and
// their email never changes, so the membership moves to the user row of the
// new email (created if needed). Nothing changes for that user in any other
// org, and this org gains nothing it did not already control.
func (s *Service) relink(ctx context.Context, tx store.Tx, r *http.Request, m scimMember, email string) (string, error) {
	org := string(tx.Org())
	var nu string
	if err := tx.QueryRow(ctx, `SELECT ensure_user($1, '')::text`, email).Scan(&nu); err != nil {
		return "", err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE org_id = $1 AND user_id = $2::uuid)`, org, nu).Scan(&exists); err != nil {
		return "", err
	}
	if exists {
		return "userName already exists", errSCIMConflict
	}
	steps := []string{
		`UPDATE memberships SET scim_external_id = NULL, scim_id = gen_random_uuid() WHERE org_id = $1 AND user_id = $2::uuid`,
		`INSERT INTO memberships (org_id, user_id, role, source, scim_external_id, active, scim_id)
			VALUES ($1, $2::uuid, $3, 'scim', nullif($4, ''), $5, $6::uuid)`,
		`UPDATE fleet_role_bindings SET user_id = $3::uuid WHERE org_id = $1 AND user_id = $2::uuid`,
		`UPDATE scim_group_members SET user_id = $3::uuid WHERE org_id = $1 AND user_id = $2::uuid`,
		`UPDATE sessions SET revoked_at = now() WHERE org_id = $1 AND user_id = $2::uuid AND revoked_at IS NULL`,
		`DELETE FROM memberships WHERE org_id = $1 AND user_id = $2::uuid`,
	}
	for i, q := range steps {
		var args []any
		switch {
		case i == 1:
			args = []any{org, nu, m.role, m.ext, m.active, m.scimID}
		case strings.Contains(q, "$3"):
			args = []any{org, m.userID, nu}
		default:
			args = []any{org, m.userID}
		}
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return "", err
		}
	}
	_, err := s.audit.Append(ctx, tx, event(r, actor(principal(r)), "scim.user.relink", "user", nu,
		map[string]any{"from": m.email, "to": email, "from_user": m.userID}))
	return "", err
}

func (s *Service) scimUserPut(w http.ResponseWriter, r *http.Request) {
	var u scim.User
	if err := scim.Decode(w, r, &u); err != nil {
		scim.Error(w, http.StatusBadRequest, "invalidSyntax", "")
		return
	}
	email, ok := userEmail(u)
	if !ok {
		scim.Error(w, http.StatusBadRequest, "invalidValue", "userName must be an email address")
		return
	}
	active := u.Active == nil || *u.Active
	ext := u.ExternalID
	m, detail, err := s.applyUserChange(r, r.PathValue("id"), userChange{active: &active, email: email, ext: &ext})
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	scim.Write(w, http.StatusOK, s.userResource(m))
}

func (s *Service) scimUserPatch(w http.ResponseWriter, r *http.Request) {
	var pr scim.Patch
	if err := scim.Decode(w, r, &pr); err != nil || len(pr.Operations) == 0 || len(pr.Operations) > 50 {
		scim.Error(w, http.StatusBadRequest, "invalidSyntax", "")
		return
	}
	var c userChange
	setField := func(name string, raw json.RawMessage) bool {
		switch strings.ToLower(name) {
		case "active":
			b, ok := scim.Bool(raw)
			if !ok {
				return false
			}
			c.active = &b
		case "username":
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return false
			}
			e, ok := normEmail(v)
			if !ok {
				return false
			}
			c.email = e
		case "externalid":
			var v string
			if json.Unmarshal(raw, &v) != nil || len(v) > 256 {
				return false
			}
			c.ext = &v
		}
		return true // other attributes (name, title, ...) are accepted and ignored
	}
	for _, op := range pr.Operations {
		switch strings.ToLower(op.Op) {
		case "replace", "add":
		case "remove":
			continue
		default:
			scim.Error(w, http.StatusBadRequest, "invalidValue", "op")
			return
		}
		if op.Path == "" {
			var obj map[string]json.RawMessage
			if json.Unmarshal(op.Value, &obj) != nil {
				scim.Error(w, http.StatusBadRequest, "invalidValue", "value")
				return
			}
			for k, v := range obj {
				if !setField(k, v) {
					scim.Error(w, http.StatusBadRequest, "invalidValue", k)
					return
				}
			}
		} else if !setField(op.Path, op.Value) {
			scim.Error(w, http.StatusBadRequest, "invalidValue", op.Path)
			return
		}
	}
	m, detail, err := s.applyUserChange(r, r.PathValue("id"), c)
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	scim.Write(w, http.StatusOK, s.userResource(m))
}

func (s *Service) scimUserDelete(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	detail := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		m, err := memberByID(ctx, tx, r.PathValue("id"))
		if err != nil {
			return err
		}
		if err := lastOwnerGuard(ctx, tx, m); err != nil {
			detail = "the last owner cannot be removed"
			return err
		}
		if err := removeMember(ctx, tx, m.userID); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "scim.user.delete", "user", m.userID, map[string]any{"email": m.email}))
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- groups

// recomputeRole sets a member's role to the highest role mapped from their
// groups (admin > auditor > viewer), viewer if none. Owners are never touched,
// and no mapping can produce owner (scim_group_roles allows admin, viewer,
// auditor only).
func (s *Service) recomputeRole(ctx context.Context, tx store.Tx, r *http.Request, userID string) error {
	org := string(tx.Org())
	var cur string
	err := tx.QueryRow(ctx, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2::uuid`, org, userID).Scan(&cur)
	if isNoRows(err) || cur == "owner" {
		return nil
	}
	if err != nil {
		return err
	}
	var want string
	if err := tx.QueryRow(ctx, `SELECT coalesce((
		SELECT r.role FROM scim_group_members gm
		JOIN scim_groups g ON g.org_id = gm.org_id AND g.id = gm.group_id
		JOIN scim_group_roles r ON r.org_id = gm.org_id
		  AND (r.group_id = g.id::text OR r.group_id = g.display_name OR r.group_id = g.external_id)
		WHERE gm.org_id = $1 AND gm.user_id = $2::uuid
		ORDER BY CASE r.role WHEN 'admin' THEN 3 WHEN 'auditor' THEN 2 ELSE 1 END DESC LIMIT 1), 'viewer')`, org, userID).Scan(&want); err != nil {
		return err
	}
	if want == cur {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE memberships SET role = $3 WHERE org_id = $1 AND user_id = $2::uuid`, org, userID, want); err != nil {
		return err
	}
	_, err = s.audit.Append(ctx, tx, event(r, actor(principal(r)), "scim.role", "user", userID, map[string]any{"from": cur, "to": want}))
	return err
}

type scimGroup struct {
	id, name, ext string
	members       []scim.Member
}

func loadGroup(ctx context.Context, tx store.Tx, id string) (scimGroup, error) {
	if !uuidRe.MatchString(id) {
		return scimGroup{}, errNotFound
	}
	g := scimGroup{}
	err := tx.QueryRow(ctx, `SELECT id::text, display_name, coalesce(external_id, '') FROM scim_groups WHERE org_id = $1 AND id = $2::uuid`,
		string(tx.Org()), id).Scan(&g.id, &g.name, &g.ext)
	if isNoRows(err) {
		return g, errNotFound
	}
	if err != nil {
		return g, err
	}
	rows, err := tx.Query(ctx, `SELECT m.scim_id::text, u.email FROM scim_group_members gm
		JOIN memberships m ON m.org_id = gm.org_id AND m.user_id = gm.user_id JOIN users u ON u.id = gm.user_id
		WHERE gm.org_id = $1 AND gm.group_id = $2::uuid ORDER BY u.email`, string(tx.Org()), id)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var m scim.Member
		if err := rows.Scan(&m.Value, &m.Display); err != nil {
			return g, err
		}
		g.members = append(g.members, m)
	}
	return g, rows.Err()
}

func (s *Service) groupResource(g scimGroup) scim.Group {
	return scim.Group{Schemas: []string{scim.GroupSchema}, ID: g.id, ExternalID: g.ext, DisplayName: g.name,
		Members: g.members, Meta: &scim.Meta{ResourceType: "Group", Location: s.cfg.PublicURL + "/scim/v2/Groups/" + g.id}}
}

// memberUserIDs resolves SCIM member values (scim_id) in this org.
func memberUserIDs(ctx context.Context, tx store.Tx, ms []scim.Member) ([]string, error) {
	var out []string
	for _, m := range ms {
		if !uuidRe.MatchString(m.Value) {
			return nil, errSCIMInvalid
		}
		var uid string
		err := tx.QueryRow(ctx, `SELECT user_id::text FROM memberships WHERE org_id = $1 AND scim_id = $2::uuid`, string(tx.Org()), m.Value).Scan(&uid)
		if isNoRows(err) {
			return nil, errSCIMInvalid
		}
		if err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, nil
}

func (s *Service) setGroupMembers(ctx context.Context, tx store.Tx, r *http.Request, gid string, add, remove []string) error {
	org := string(tx.Org())
	for _, u := range add {
		if _, err := tx.Exec(ctx, `INSERT INTO scim_group_members (org_id, group_id, user_id) VALUES ($1, $2::uuid, $3::uuid) ON CONFLICT DO NOTHING`,
			org, gid, u); err != nil {
			return err
		}
	}
	for _, u := range remove {
		if _, err := tx.Exec(ctx, `DELETE FROM scim_group_members WHERE org_id = $1 AND group_id = $2::uuid AND user_id = $3::uuid`, org, gid, u); err != nil {
			return err
		}
	}
	for _, u := range append(add, remove...) {
		if err := s.recomputeRole(ctx, tx, r, u); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) scimGroupsList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	start, count, ok := scim.Paging(r)
	if !ok {
		scim.Error(w, http.StatusBadRequest, "invalidValue", "startIndex or count")
		return
	}
	where, args := "", []any{string(p.Org)}
	if f := r.URL.Query().Get("filter"); f != "" {
		flt, err := scim.ParseFilter(f, "displayName", "externalId")
		if err != nil {
			scim.Error(w, http.StatusBadRequest, "invalidFilter", "only displayName eq and externalId eq are supported")
			return
		}
		col := "display_name"
		if flt.Attr == "externalId" {
			col = "external_id"
		}
		where, args = ` AND `+col+` = $2`, append(args, flt.Value)
	}
	list := scim.List{Schemas: []string{scim.ListSchema}, StartIndex: start, Resources: []any{}}
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM scim_groups WHERE org_id = $1`+where, args...).Scan(&list.TotalResults); err != nil {
			return err
		}
		n := len(args)
		rows, err := tx.Query(ctx, `SELECT id::text FROM scim_groups WHERE org_id = $1`+where+` ORDER BY display_name OFFSET $`+itoa(n+1)+` LIMIT $`+itoa(n+2),
			append(args, start-1, count)...)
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
		for _, id := range ids {
			g, err := loadGroup(ctx, tx, id)
			if err != nil {
				return err
			}
			list.Resources = append(list.Resources, s.groupResource(g))
		}
		return rows.Err()
	})
	if err != nil {
		s.scimTxErr(w, r, err, "")
		return
	}
	list.ItemsPerPage = len(list.Resources)
	scim.Write(w, http.StatusOK, list)
}

func (s *Service) scimGroupGet(w http.ResponseWriter, r *http.Request) {
	var g scimGroup
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		g, err = loadGroup(ctx, tx, r.PathValue("id"))
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, "")
		return
	}
	scim.Write(w, http.StatusOK, s.groupResource(g))
}

func (s *Service) scimGroupCreate(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var in scim.Group
	if err := scim.Decode(w, r, &in); err != nil {
		scim.Error(w, http.StatusBadRequest, "invalidSyntax", "")
		return
	}
	name := strings.TrimSpace(in.DisplayName)
	if name == "" || len(name) > 256 || len(in.ExternalID) > 256 {
		scim.Error(w, http.StatusBadRequest, "invalidValue", "displayName")
		return
	}
	var g scimGroup
	detail := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		users, err := memberUserIDs(ctx, tx, in.Members)
		if err != nil {
			detail = "unknown member"
			return err
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO scim_groups (org_id, display_name, external_id) VALUES ($1, $2, nullif($3, ''))
			ON CONFLICT DO NOTHING RETURNING id::text`, string(p.Org), name, in.ExternalID).Scan(&id)
		if isNoRows(err) {
			detail = "displayName already exists"
			return errSCIMConflict
		}
		if err != nil {
			return err
		}
		if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "scim.group.create", "scim_group", id, map[string]any{"name": name})); err != nil {
			return err
		}
		if err := s.setGroupMembers(ctx, tx, r, id, users, nil); err != nil {
			return err
		}
		g, err = loadGroup(ctx, tx, id)
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	scim.Write(w, http.StatusCreated, s.groupResource(g))
}

func (s *Service) scimGroupPatch(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var pr scim.Patch
	if err := scim.Decode(w, r, &pr); err != nil || len(pr.Operations) == 0 || len(pr.Operations) > 50 {
		scim.Error(w, http.StatusBadRequest, "invalidSyntax", "")
		return
	}
	var g scimGroup
	detail := ""
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		if g, err = loadGroup(ctx, tx, r.PathValue("id")); err != nil {
			return err
		}
		for _, op := range pr.Operations {
			kind, path := strings.ToLower(op.Op), strings.TrimSpace(op.Path)
			lp := strings.ToLower(path)
			switch {
			case (kind == "replace" || kind == "add") && lp == "displayname":
				var v string
				if json.Unmarshal(op.Value, &v) != nil || strings.TrimSpace(v) == "" {
					detail = "displayName"
					return errSCIMInvalid
				}
				if err := s.renameGroup(ctx, tx, r, g.id, v); err != nil {
					return err
				}
			case kind == "replace" && path == "":
				var obj struct {
					DisplayName string        `json:"displayName"`
					Members     []scim.Member `json:"members"`
				}
				if json.Unmarshal(op.Value, &obj) != nil {
					detail = "value"
					return errSCIMInvalid
				}
				if obj.DisplayName != "" {
					if err := s.renameGroup(ctx, tx, r, g.id, obj.DisplayName); err != nil {
						return err
					}
				}
				if obj.Members != nil {
					if err := s.replaceMembers(ctx, tx, r, g, obj.Members); err != nil {
						return err
					}
				}
			case lp == "members" && (kind == "add" || kind == "remove" || kind == "replace"):
				var ms []scim.Member
				if len(op.Value) > 0 && json.Unmarshal(op.Value, &ms) != nil {
					detail = "members"
					return errSCIMInvalid
				}
				if kind == "replace" || (kind == "remove" && len(ms) == 0) {
					if kind == "remove" {
						ms = []scim.Member{}
					}
					if err := s.replaceMembers(ctx, tx, r, g, ms); err != nil {
						return err
					}
					break
				}
				users, err := memberUserIDs(ctx, tx, ms)
				if err != nil {
					detail = "unknown member"
					return err
				}
				if kind == "add" {
					err = s.setGroupMembers(ctx, tx, r, g.id, users, nil)
				} else {
					err = s.setGroupMembers(ctx, tx, r, g.id, nil, users)
				}
				if err != nil {
					return err
				}
			case kind == "remove" && strings.HasPrefix(lp, "members[value eq "):
				v := strings.TrimSuffix(path[len("members[value eq "):], "]")
				var id string
				if json.Unmarshal([]byte(v), &id) != nil {
					detail = "path"
					return errSCIMInvalid
				}
				users, err := memberUserIDs(ctx, tx, []scim.Member{{Value: id}})
				if err != nil {
					detail = "unknown member"
					return err
				}
				if err := s.setGroupMembers(ctx, tx, r, g.id, nil, users); err != nil {
					return err
				}
			default:
				detail = "unsupported operation"
				return errSCIMInvalid
			}
		}
		if _, err := s.audit.Append(ctx, tx, event(r, actor(p), "scim.group.update", "scim_group", g.id, map[string]any{"operations": len(pr.Operations)})); err != nil {
			return err
		}
		g, err = loadGroup(ctx, tx, g.id)
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, detail)
		return
	}
	scim.Write(w, http.StatusOK, s.groupResource(g))
}

// renameGroup renames a group and recomputes its members' roles: mappings
// may match a group by display name, so a rename can grant or remove a role.
func (s *Service) renameGroup(ctx context.Context, tx store.Tx, r *http.Request, id, name string) error {
	_, err := tx.Exec(ctx, `UPDATE scim_groups SET display_name = $3 WHERE org_id = $1 AND id = $2::uuid`, string(tx.Org()), id, strings.TrimSpace(name))
	if sqlState(err) == uniqueViolation {
		return errSCIMConflict
	}
	if err != nil {
		return err
	}
	return s.recomputeRoles(ctx, tx, r, `SELECT user_id::text FROM scim_group_members WHERE org_id = $1 AND group_id = $2::uuid`, id)
}

// recomputeRoles runs recomputeRole for every user id the query returns
// (bound to the org as $1, then args).
func (s *Service) recomputeRoles(ctx context.Context, tx store.Tx, r *http.Request, q string, args ...any) error {
	rows, err := tx.Query(ctx, q, append([]any{string(tx.Org())}, args...)...)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		if err := s.recomputeRole(ctx, tx, r, u); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) replaceMembers(ctx context.Context, tx store.Tx, r *http.Request, g scimGroup, ms []scim.Member) error {
	want, err := memberUserIDs(ctx, tx, ms)
	if err != nil {
		return err
	}
	cur, err := memberUserIDs(ctx, tx, g.members)
	if err != nil {
		return err
	}
	in := map[string]bool{}
	for _, u := range want {
		in[u] = true
	}
	var remove []string
	for _, u := range cur {
		if !in[u] {
			remove = append(remove, u)
		}
	}
	return s.setGroupMembers(ctx, tx, r, g.id, want, remove)
}

func (s *Service) scimGroupDelete(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	err := s.db.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		g, err := loadGroup(ctx, tx, r.PathValue("id"))
		if err != nil {
			return err
		}
		users, err := memberUserIDs(ctx, tx, g.members)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM scim_groups WHERE org_id = $1 AND id = $2::uuid`, string(p.Org), g.id); err != nil {
			return err
		}
		for _, u := range users {
			if err := s.recomputeRole(ctx, tx, r, u); err != nil {
				return err
			}
		}
		_, err = s.audit.Append(ctx, tx, event(r, actor(p), "scim.group.delete", "scim_group", g.id, map[string]any{"name": g.name}))
		return err
	})
	if err != nil {
		s.scimTxErr(w, r, err, "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
