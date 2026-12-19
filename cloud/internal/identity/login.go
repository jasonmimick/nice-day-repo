// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var (
	errNoAccess = errors.New("identity: no access") // 401, never says why
	errConflict = errors.New("identity: conflict")
)

// issued is a new session to set as a cookie.
type issued struct {
	cookie  redact.Secret
	expires time.Time
}

// createSession inserts a session for user in tx's org.
func createSession(ctx context.Context, tx store.Tx, user, via string) (issued, error) {
	c, csrf := session.NewSecret(), session.NewSecret()
	exp := time.Now().Add(session.AbsoluteTimeout)
	_, err := tx.Exec(ctx, `INSERT INTO sessions (sha256, user_id, org_id, csrf, via, expires_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6)`, session.Hash(c.Reveal()), user, string(tx.Org()), csrf.Reveal(), via, exp)
	return issued{cookie: c, expires: exp}, err
}

func revokeUserSessions(ctx context.Context, tx store.Tx, user string) error {
	_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now()
		WHERE org_id = $1 AND user_id = $2::uuid AND revoked_at IS NULL`, string(tx.Org()), user)
	return err
}

// finishLogin sets the new cookie, revokes the session the browser held
// before (one org per session; no fixation), and redirects to the console.
func (s *Service) finishLogin(w http.ResponseWriter, r *http.Request, is issued) {
	if old := session.FromRequest(r); old != "" {
		s.revokeCookie(r.Context(), old)
	}
	http.SetCookie(w, session.Cookie(is.cookie, is.expires, s.secure()))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.cfg.PublicURL+"/", http.StatusFound)
}

func (s *Service) revokeCookie(ctx context.Context, cookie string) {
	h := session.Hash(cookie)
	var org string
	if err := s.db.System(ctx, "auth_session", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text FROM auth_session($1)`, h).Scan(&org)
	}); err != nil {
		return
	}
	s.db.InTenant(tenant.WithOrg(ctx, tenant.OrgID(org)), func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE org_id = $1 AND sha256 = $2 AND revoked_at IS NULL`, org, h)
		return err
	})
}

// ---------------------------------------------------------------- /setup

func (s *Service) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Hosted || s.cfg.SetupTokenSecret == "" {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	tok, ok := bearer(r.Header.Get("Authorization"))
	want, err := s.secrets.Get(r.Context(), s.cfg.SetupTokenSecret)
	if err != nil {
		s.fail(w, r, errors.New("setup token secret unavailable"))
		return
	}
	wantS := strings.TrimSpace(string(want))
	if !ok || len(wantS) < 16 || subtle.ConstantTimeCompare([]byte(tok), []byte(wantS)) != 1 {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	var in struct {
		OrgName    string `json:"org_name"`
		OrgSlug    string `json:"org_slug"`
		AdminEmail string `json:"admin_email"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	email, ok := normEmail(in.AdminEmail)
	if !ok || !slugRe.MatchString(in.OrgSlug) || strings.TrimSpace(in.OrgName) == "" || len(in.OrgName) > 200 {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "org_name, org_slug or admin_email")
		return
	}
	var done bool
	if err := s.db.System(r.Context(), "setup_done", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT setup_done()`).Scan(&done)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	if done {
		writeErr(w, http.StatusConflict, "conflict", "setup already done")
		return
	}
	org := tenant.OrgID(newUUID())
	var is issued
	var uid string
	err = s.db.InTenant(tenant.WithOrg(r.Context(), org), func(ctx context.Context, tx store.Tx) error {
		var err error
		uid, is, err = s.createOrgWithOwner(ctx, tx, r, OrgInput{ID: org, Slug: in.OrgSlug, Name: in.OrgName,
			Region: s.cfg.Region, Plan: "enterprise"}, email, "setup")
		return err
	})
	if errors.Is(err, errConflict) {
		writeErr(w, http.StatusConflict, "conflict", "setup already done")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, session.Cookie(is.cookie, is.expires, s.secure()))
	me, err := s.me(tenant.WithOrg(r.Context(), org), uid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, me)
}

// createOrgWithOwner bootstraps an org (tx is already in its tenant), adds
// email as owner and opens a session.
func (s *Service) createOrgWithOwner(ctx context.Context, tx store.Tx, r *http.Request, in OrgInput, email, how string) (string, issued, error) {
	if err := s.cfg.Bootstrap(ctx, tx, in); err != nil {
		if sqlState(err) == uniqueViolation {
			return "", issued{}, errConflict
		}
		return "", issued{}, err
	}
	var uid string
	if err := tx.QueryRow(ctx, `SELECT ensure_user($1, '')::text`, email).Scan(&uid); err != nil {
		return "", issued{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role, source) VALUES ($1, $2::uuid, 'owner', 'signup')`,
		string(in.ID), uid); err != nil {
		return "", issued{}, err
	}
	is, err := createSession(ctx, tx, uid, session.ViaMagicLink)
	if err != nil {
		return "", issued{}, err
	}
	a := audit.Actor{Type: audit.ActorUser, ID: uid, Label: email}
	if _, err := s.audit.Append(ctx, tx, event(r, a, "org.create", "org", string(in.ID), map[string]any{"slug": in.Slug, "via": how})); err != nil {
		return "", issued{}, err
	}
	if _, err := s.audit.Append(ctx, tx, event(r, a, "auth.login", "user", uid, map[string]any{"method": session.ViaMagicLink})); err != nil {
		return "", issued{}, err
	}
	return uid, is, nil
}

// ---------------------------------------------------------------- /auth/login

type loginTarget struct {
	org        tenant.OrgID
	enforced   bool
	connID     string
	connKind   string
	domainOK   bool // email domain verified for this org
	member     bool
	active     bool
	role       string
	linkVia    string
	redirectTo string
}

// handleLogin decides the next step. The answer is check_email unless the
// email must go to an SSO connection, and that decision never depends on
// whether a user or membership exists: with an org named, an SSO-enforced org
// redirects everyone (its owners are also mailed a break-glass link), and an
// org with SSO on a verified domain redirects everyone with that domain.
// Links are created and mailed in the background, so the response time does
// not tell a member from a stranger either.
func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
		Org   string `json:"org"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	email, ok := normEmail(in.Email)
	if !ok || (in.Org != "" && !slugRe.MatchString(in.Org)) {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "email or org")
		return
	}
	ctx := r.Context()
	checkEmail := func() { writeJSON(w, http.StatusOK, map[string]string{"next": "check_email"}) }

	if in.Org != "" {
		var id *string
		if err := s.db.System(ctx, "org_id_for_slug", func(ctx context.Context, tx store.Tx) error {
			return tx.QueryRow(ctx, `SELECT org_id_for_slug($1)::text`, in.Org).Scan(&id)
		}); err != nil {
			s.fail(w, r, err)
			return
		}
		if id == nil {
			checkEmail()
			return
		}
		org := tenant.OrgID(*id)
		t, err := s.loginTarget(ctx, org, email)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if t.linkVia != "" {
			bg := t.linkVia == session.ViaBreakGlass
			s.background(ctx, "login_link", func(ctx context.Context) error { return s.sendLoginLink(ctx, email, org, bg) })
		}
		if t.redirectTo != "" {
			s.ssoRedirect(w, t.connID, t.connKind, email)
			return
		}
		checkEmail()
		return
	}
	// No org named: an org that verified this email's domain and has SSO
	// takes the login (decided by the domain alone).
	var org, conn, kind string
	err := s.db.System(ctx, "sso_for_domain", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text, connection_id::text, kind FROM sso_for_domain($1) ORDER BY kind LIMIT 1`,
			emailDomain(email)).Scan(&org, &conn, &kind)
	})
	if err != nil && !isNoRows(err) {
		s.fail(w, r, err)
		return
	}
	if err == nil {
		s.ssoRedirect(w, conn, kind, email)
		return
	}
	// Otherwise a link for the first org (by slug) where this user may use
	// one. SSO-only orgs are reached through their domain or by name; their
	// owners still get a break-glass link here.
	s.background(ctx, "login_link", func(ctx context.Context) error {
		orgs, err := s.orgsForEmail(ctx, email)
		if err != nil {
			return err
		}
		for _, org := range orgs {
			t, err := s.loginTarget(ctx, org, email)
			if err != nil {
				return err
			}
			if t.linkVia != "" {
				return s.sendLoginLink(ctx, email, org, t.linkVia == session.ViaBreakGlass)
			}
		}
		return nil
	})
	checkEmail()
}

func (s *Service) ssoRedirect(w http.ResponseWriter, conn, kind, email string) {
	u := s.cfg.PublicURL + "/auth/" + kind + "/" + conn + "/start?login_hint=" + url.QueryEscape(email)
	writeJSON(w, http.StatusOK, map[string]string{"next": "redirect", "redirect_url": u})
}

// orgsForEmail lists the orgs of an existing user, without creating one.
func (s *Service) orgsForEmail(ctx context.Context, email string) ([]tenant.OrgID, error) {
	var out []tenant.OrgID
	err := s.db.System(ctx, "orgs_for_user", func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT o.org_id::text FROM orgs_for_user(user_id_for_email($1)) o ORDER BY o.slug`, email)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, tenant.OrgID(id))
		}
		return rows.Err()
	})
	return out, err
}

// loginTarget reads, in org's tenant, what decides how email signs in there.
func (s *Service) loginTarget(ctx context.Context, org tenant.OrgID, email string) (loginTarget, error) {
	t := loginTarget{org: org}
	err := s.db.InTenant(tenant.WithOrg(ctx, org), func(ctx context.Context, tx store.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT sso_enforced FROM orgs WHERE id = $1 AND deleted_at IS NULL`, string(org)).
			Scan(&t.enforced); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT id::text, kind FROM sso_connections WHERE org_id = $1 AND enabled ORDER BY kind LIMIT 1`,
			string(org)).Scan(&t.connID, &t.connKind)
		if err != nil && !isNoRows(err) {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_domains WHERE org_id = $1 AND domain = $2 AND verified_at IS NOT NULL)`,
			string(org), emailDomain(email)).Scan(&t.domainOK); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT m.role, m.active FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.org_id = $1 AND u.email = $2`, string(org), email).Scan(&t.role, &t.active)
		if err != nil && !isNoRows(err) {
			return err
		}
		t.member = err == nil
		return nil
	})
	if isNoRows(err) {
		return loginTarget{}, nil
	}
	if err != nil {
		return t, err
	}
	// redirectTo must not depend on membership (enumeration); linkVia may,
	// because links are sent in the background and the answer is the same.
	owner := t.member && t.active && t.role == string(rbac.Owner)
	switch {
	case t.enforced:
		if t.connID != "" {
			t.redirectTo = t.connID
		}
		if owner {
			t.linkVia = session.ViaBreakGlass
		}
	case t.connID != "" && t.domainOK:
		t.redirectTo = t.connID
	case t.member && t.active:
		t.linkVia = session.ViaMagicLink
	}
	return t, nil
}

func (s *Service) sendLoginLink(ctx context.Context, email string, org tenant.OrgID, breakGlass bool) error {
	link := session.NewSecret()
	var ok bool
	if err := s.db.System(ctx, "magic_link_create", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT magic_link_create($1, $2, $3::uuid, 'login', NULL, make_interval(secs => $4))`,
			session.Hash(link.Reveal()), email, string(org), session.MagicLinkTTL.Seconds()).Scan(&ok)
	}); err != nil || !ok {
		return err // !ok: rate limited; answer the same
	}
	subj := "Your Nice Day Cloud sign-in link"
	if breakGlass {
		subj = "Break-glass sign-in link (your org enforces SSO)"
	}
	return s.cfg.Mailer.Send(ctx, Message{To: email, Subject: subj,
		Body: redact.Secret("Sign in (valid 15 minutes, single use):\n\n" + s.cfg.PublicURL + "/auth/magic/" + link.Reveal() + "\n")})
}

// ---------------------------------------------------------------- /auth/signup

func (s *Service) handleSignup(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Hosted {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	var in struct {
		Email   string `json:"email"`
		OrgName string `json:"org_name"`
		OrgSlug string `json:"org_slug"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	email, ok := normEmail(in.Email)
	if !ok || !slugRe.MatchString(in.OrgSlug) || strings.TrimSpace(in.OrgName) == "" || len(in.OrgName) > 200 {
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "email, org_name or org_slug")
		return
	}
	signup, _ := json.Marshal(map[string]string{"org_name": strings.TrimSpace(in.OrgName), "org_slug": in.OrgSlug})
	link := session.NewSecret()
	var created bool
	if err := s.db.System(r.Context(), "magic_link_create", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT magic_link_create($1, $2, NULL, 'signup', $3::jsonb, make_interval(secs => $4))`,
			session.Hash(link.Reveal()), email, string(signup), session.MagicLinkTTL.Seconds()).Scan(&created)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	if created {
		msg := Message{To: email, Subject: "Create your Nice Day Cloud org",
			Body: redact.Secret("Finish creating " + in.OrgSlug + " (valid 15 minutes, single use):\n\n" +
				s.cfg.PublicURL + "/auth/magic/" + link.Reveal() + "\n")}
		s.background(r.Context(), "signup_link", func(ctx context.Context) error { return s.cfg.Mailer.Send(ctx, msg) })
	}
	w.WriteHeader(http.StatusAccepted)
}

// ---------------------------------------------------------------- /auth/magic/{token}

// A link is consumed only by a POST from our own confirm page, never by the
// GET that opening it sends: mail scanners and link previewers fetch links
// and would otherwise burn them (or sign their own crawler in). The GET sets a
// random confirm value in a SameSite=Strict cookie and puts the same value in
// the page's form; the POST must carry both (double submit), so a cross-site
// page cannot make a browser consume a link (login CSRF) either.

const magicConfirmField = "confirm"

func (s *Service) magicConfirmCookie() string {
	if s.secure() {
		return "__Host-nd_magic" // Secure, Path=/, no Domain: a sibling subdomain cannot plant it
	}
	return "nd_magic"
}

var magicPage = template.Must(template.New("magic").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<meta name="referrer" content="same-origin"><title>Sign in to Nice Day Cloud</title></head>
<body><main><h1>Sign in to Nice Day Cloud</h1>
<p>Continue to finish signing in. The link works once and expires 15 minutes after it was sent.</p>
<form method="post" action="{{.Action}}"><input type="hidden" name="confirm" value="{{.Confirm}}">
<button type="submit">Continue</button></form></main></body></html>
`))

// handleMagicConfirm answers GET /auth/magic/{token}: a confirm page (or, for
// Accept: application/json, {next: confirm, method, action, confirm}). It
// does not touch the database, so prefetching a link changes nothing.
func (s *Service) handleMagicConfirm(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	if !session.WellFormed(tok) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	confirm := session.NewSecret()
	http.SetCookie(w, &http.Cookie{Name: s.magicConfirmCookie(), Value: confirm.Reveal(), Path: "/",
		MaxAge: int(session.MagicLinkTTL.Seconds()), HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteStrictMode})
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	// same-origin, not no-referrer: under no-referrer browsers send
	// "Origin: null" on the form POST, which magicConfirmed must refuse. The
	// page loads nothing and posts only to this origin, so the token in the
	// URL never leaves it.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	action := "/auth/magic/" + tok
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Accept")); mt == "application/json" {
		writeJSON(w, http.StatusOK, map[string]string{"next": "confirm", "method": http.MethodPost,
			"action": s.cfg.PublicURL + action, magicConfirmField: confirm.Reveal()})
		return
	}
	h.Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	magicPage.Execute(w, struct{ Action, Confirm string }{action, confirm.Reveal()})
}

// magicConfirmed checks the POST: same-origin (Origin / Sec-Fetch-Site when
// sent), and the confirm value in the body equal to the confirm cookie.
func (s *Service) magicConfirmed(w http.ResponseWriter, r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && o != s.publicOrigin() {
		return false
	}
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
		return false
	}
	ck, err := r.Cookie(s.magicConfirmCookie())
	if err != nil || !session.WellFormed(ck.Value) {
		return false
	}
	var got string
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch mt {
	case "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		if r.ParseForm() != nil {
			return false
		}
		got = r.PostForm.Get(magicConfirmField)
	case "application/json":
		var in struct {
			Confirm string `json:"confirm"`
		}
		if decode(w, r, &in) != nil {
			return false
		}
		got = in.Confirm
	default:
		return false
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(ck.Value)) == 1
}

func (s *Service) publicOrigin() string {
	u, err := url.Parse(s.cfg.PublicURL)
	if err != nil {
		return s.cfg.PublicURL
	}
	return u.Scheme + "://" + u.Host
}

// handleMagic answers POST /auth/magic/{token}: consumes the link once and
// signs in (or creates the org for a signup link).
func (s *Service) handleMagic(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	if !session.WellFormed(tok) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	if !s.magicConfirmed(w, r) {
		writeErr(w, http.StatusForbidden, "csrf", "open the link and confirm on its page")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: s.magicConfirmCookie(), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteStrictMode})
	var email, purpose string
	var org, signup *string
	err := s.db.System(r.Context(), "magic_link_consume", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT email, org_id::text, purpose, signup::text FROM magic_link_consume($1)`,
			session.Hash(tok)).Scan(&email, &org, &purpose, &signup)
	})
	if isNoRows(err) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "link expired or already used")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch {
	case purpose == "signup" && signup != nil && s.cfg.Hosted:
		var in struct {
			Name string `json:"org_name"`
			Slug string `json:"org_slug"`
		}
		if err := json.Unmarshal([]byte(*signup), &in); err != nil {
			s.fail(w, r, err)
			return
		}
		id := tenant.OrgID(newUUID())
		var is issued
		err := s.db.InTenant(tenant.WithOrg(r.Context(), id), func(ctx context.Context, tx store.Tx) error {
			var err error
			_, is, err = s.createOrgWithOwner(ctx, tx, r, OrgInput{ID: id, Slug: in.Slug, Name: in.Name, Region: s.cfg.Region, Plan: "free"}, email, "signup")
			return err
		})
		if errors.Is(err, errConflict) {
			writeErr(w, http.StatusConflict, "conflict", "that org slug is taken; sign up again with another")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.finishLogin(w, r, is)
	case purpose == "login" && org != nil:
		is, err := s.magicLogin(r, tenant.OrgID(*org), email)
		if errors.Is(err, errNoAccess) {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.finishLogin(w, r, is)
	default:
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
	}
}

// magicLogin re-checks the org's rules at use time: the member must still be
// active, and if SSO became enforced since the link was sent only an owner
// may continue (break glass, audited).
func (s *Service) magicLogin(r *http.Request, org tenant.OrgID, email string) (issued, error) {
	var is issued
	err := s.db.InTenant(tenant.WithOrg(r.Context(), org), func(ctx context.Context, tx store.Tx) error {
		var uid, role string
		var enforced bool
		err := tx.QueryRow(ctx, `SELECT m.user_id::text, m.role, o.sso_enforced FROM memberships m
			JOIN users u ON u.id = m.user_id JOIN orgs o ON o.id = m.org_id
			WHERE m.org_id = $1 AND u.email = $2 AND m.active AND o.deleted_at IS NULL`, string(org), email).Scan(&uid, &role, &enforced)
		if isNoRows(err) {
			return errNoAccess
		}
		if err != nil {
			return err
		}
		via, action := session.ViaMagicLink, "auth.login"
		if enforced {
			if role != string(rbac.Owner) {
				return errNoAccess
			}
			via, action = session.ViaBreakGlass, "auth.break_glass"
		}
		if is, err = createSession(ctx, tx, uid, via); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, audit.Actor{Type: audit.ActorUser, ID: uid, Label: email},
			action, "user", uid, map[string]any{"method": via}))
		return err
	})
	return is, err
}

// ---------------------------------------------------------------- /auth/logout

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, ok, err := s.Authenticate(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if ok && p.Kind == KindUser {
		if !csrfOK(r, p.CSRF) {
			writeErr(w, http.StatusForbidden, "csrf", "")
			return
		}
		c := session.FromRequest(r)
		err := s.db.InTenant(tenant.WithOrg(r.Context(), p.Org), func(ctx context.Context, tx store.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE org_id = $1 AND sha256 = $2`,
				string(p.Org), session.Hash(c)); err != nil {
				return err
			}
			_, err := s.audit.Append(ctx, tx, event(r, actor(p), "auth.logout", "user", p.ID, nil))
			return err
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, session.ClearCookie(s.secure()))
	w.WriteHeader(http.StatusNoContent)
}
