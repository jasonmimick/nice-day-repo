// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	crewsaml "github.com/crewjam/saml"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/oidc"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/saml"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

const (
	stateCookie = "nd_sso_state"
	// samlCookie binds an SP-initiated SAML login to the browser that started
	// it. The IdP POSTs the response cross-site, so it must be SameSite=None.
	samlCookie = "nd_saml_req"
	stateTTL   = 10 * time.Minute
)

// connConfig is sso_connections.config. It never holds secrets.
type connConfig struct {
	Issuer            string `json:"issuer,omitempty"`
	ClientID          string `json:"client_id,omitempty"`
	IDPMetadataURL    string `json:"idp_metadata_url,omitempty"`
	IDPMetadataXML    string `json:"idp_metadata_xml,omitempty"`
	AllowIDPInitiated bool   `json:"allow_idp_initiated,omitempty"`
}

type conn struct {
	id, kind string
	org      tenant.OrgID
	enabled  bool
	cfg      connConfig
	secret   redact.Secret
	jitRole  *string
}

func secretAAD(org tenant.OrgID, id string) []byte {
	return []byte("sso_connections:" + string(org) + ":" + id)
}

// loadConn finds a connection by the id in an SSO URL (sso_connection_org)
// and reads it in its org's tenant. ok is false for an unknown id, another
// kind, or (when needEnabled) a disabled connection.
func (s *Service) loadConn(ctx context.Context, id, kind string, needEnabled bool) (conn, bool, error) {
	if !uuidRe.MatchString(id) {
		return conn{}, false, nil
	}
	c := conn{id: id}
	var org string
	err := s.db.System(ctx, "sso_connection_org", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text, kind, enabled FROM sso_connection_org($1::uuid)`, id).Scan(&org, &c.kind, &c.enabled)
	})
	if isNoRows(err) {
		return conn{}, false, nil
	}
	if err != nil {
		return conn{}, false, err
	}
	if c.kind != kind || (needEnabled && !c.enabled) {
		return conn{}, false, nil
	}
	c.org = tenant.OrgID(org)
	var raw string
	var ct []byte
	err = s.db.InTenant(tenant.WithOrg(ctx, c.org), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT config::text, secret_ciphertext, jit_role FROM sso_connections WHERE org_id = $1 AND id = $2::uuid`,
			org, id).Scan(&raw, &ct, &c.jitRole)
	})
	if err != nil {
		return conn{}, false, err
	}
	if err := json.Unmarshal([]byte(raw), &c.cfg); err != nil {
		return conn{}, false, err
	}
	if len(ct) > 0 {
		pt, err := s.kms.Decrypt(ctx, ct, secretAAD(c.org, id))
		if err != nil {
			return conn{}, false, errors.New("identity: decrypt sso client secret failed")
		}
		c.secret = redact.Secret(pt)
	}
	return c, true, nil
}

func (s *Service) oidcConn(c conn) oidc.Connection {
	return oidc.Connection{Issuer: c.cfg.Issuer, ClientID: c.cfg.ClientID, ClientSecret: c.secret,
		RedirectURL: s.cfg.PublicURL + "/auth/oidc/" + c.id + "/callback"}
}

func (s *Service) storeState(ctx context.Context, c conn, key, nonce, verifier string) error {
	return s.db.InTenant(tenant.WithOrg(ctx, c.org), func(ctx context.Context, tx store.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sso_login_states WHERE org_id = $1 AND expires_at < now()`, string(c.org)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO sso_login_states (sha256, org_id, connection_id, nonce, pkce_verifier, expires_at)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, now() + make_interval(secs => $6))`,
			session.Hash(key), string(c.org), c.id, nonce, verifier, stateTTL.Seconds())
		return err
	})
}

// consumeState deletes a pending login once and returns it; ok is false if it
// is unknown, used, expired or for another connection.
func (s *Service) consumeState(ctx context.Context, c conn, key string) (nonce, verifier string, ok bool, err error) {
	err = s.db.InTenant(tenant.WithOrg(ctx, c.org), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `DELETE FROM sso_login_states WHERE org_id = $1 AND sha256 = $2 AND connection_id = $3::uuid
			AND expires_at > now() RETURNING nonce, pkce_verifier`, string(c.org), session.Hash(key), c.id).Scan(&nonce, &verifier)
	})
	if isNoRows(err) {
		return "", "", false, nil
	}
	return nonce, verifier, err == nil, err
}

// ---------------------------------------------------------------- OIDC

func (s *Service) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	c, ok, err := s.loadConn(r.Context(), r.PathValue("connection"), "oidc", true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	state, nonce, verifier := session.NewSecret().Reveal(), session.NewSecret().Reveal(), oidc.NewVerifier()
	hint, _ := normEmail(r.URL.Query().Get("login_hint"))
	u, err := s.rp.AuthURL(r.Context(), s.oidcConn(c), state, nonce, verifier, hint)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "idp_unavailable", "the identity provider could not be reached")
		return
	}
	if err := s.storeState(r.Context(), c, state, nonce, verifier); err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/auth/oidc/" + c.id + "/",
		MaxAge: int(stateTTL.Seconds()), HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, u, http.StatusFound)
}

func (s *Service) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	state, code := q.Get("state"), q.Get("code")
	ck, _ := r.Cookie(stateCookie)
	// The state must come back in the same browser that started the login
	// (login CSRF), and must be pending in the database (replay).
	if q.Get("error") != "" || code == "" || !session.WellFormed(state) || ck == nil ||
		subtle.ConstantTimeCompare([]byte(ck.Value), []byte(state)) != 1 {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	c, ok, err := s.loadConn(ctx, r.PathValue("connection"), "oidc", true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	nonce, verifier, ok, err := s.consumeState(ctx, c, state)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/auth/oidc/" + c.id + "/", MaxAge: -1, HttpOnly: true, Secure: s.secure()})
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	id, err := s.rp.Exchange(ctx, s.oidcConn(c), code, verifier, nonce)
	if err != nil {
		s.loginFailed(r, c, "oidc", err)
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	s.completeSSO(w, r, c, id.Email, session.ViaOIDC)
}

// loginFailed audits an SSO failure in the connection's org (no token data).
func (s *Service) loginFailed(r *http.Request, c conn, method string, cause error) {
	s.db.InTenant(tenant.WithOrg(r.Context(), c.org), func(ctx context.Context, tx store.Tx) error {
		_, err := s.audit.Append(ctx, tx, event(r, audit.Actor{Type: audit.ActorSystem, ID: "identity", Label: "identity"},
			"auth.login_failed", "sso_connection", c.id, map[string]any{"method": method, "reason": cause.Error()}))
		return err
	})
}

// completeSSO signs email into the connection's org (and only that org).
// Existing active members sign in. Someone without a membership is created
// (JIT, with the connection's jit_role) only if JIT is on and the email's
// domain is verified by this org; everyone else is refused.
func (s *Service) completeSSO(w http.ResponseWriter, r *http.Request, c conn, email, via string) {
	var is issued
	err := s.db.InTenant(tenant.WithOrg(r.Context(), c.org), func(ctx context.Context, tx store.Tx) error {
		var uid, role string
		var active bool
		err := tx.QueryRow(ctx, `SELECT m.user_id::text, m.role, m.active FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.org_id = $1 AND u.email = $2`, string(c.org), email).Scan(&uid, &role, &active)
		switch {
		case err == nil && !active:
			return errNoAccess
		case isNoRows(err):
			var verified bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_domains WHERE org_id = $1 AND domain = $2 AND verified_at IS NOT NULL)`,
				string(c.org), emailDomain(email)).Scan(&verified); err != nil {
				return err
			}
			if c.jitRole == nil || !verified {
				return errNoAccess
			}
			if err := tx.QueryRow(ctx, `SELECT ensure_user($1, '')::text`, email).Scan(&uid); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role, source) VALUES ($1, $2::uuid, $3, 'sso_jit')`,
				string(c.org), uid, *c.jitRole); err != nil {
				return err
			}
			if _, err := s.audit.Append(ctx, tx, event(r, audit.Actor{Type: audit.ActorUser, ID: uid, Label: email},
				"member.jit", "user", uid, map[string]any{"role": *c.jitRole, "connection": c.id})); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		if is, err = createSession(ctx, tx, uid, via); err != nil {
			return err
		}
		_, err = s.audit.Append(ctx, tx, event(r, audit.Actor{Type: audit.ActorUser, ID: uid, Label: email},
			"auth.login", "user", uid, map[string]any{"method": via, "connection": c.id}))
		return err
	})
	if errors.Is(err, errNoAccess) {
		s.loginFailed(r, c, via, errors.New("no membership and no JIT for this email"))
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.finishLogin(w, r, is)
}

// ---------------------------------------------------------------- SAML

func (s *Service) samlConn(c conn) saml.Connection {
	return saml.Connection{ID: c.id, BaseURL: s.cfg.PublicURL, IDPMetadataXML: []byte(c.cfg.IDPMetadataXML),
		AllowIDPInitiated: c.cfg.AllowIDPInitiated}
}

func (s *Service) handleSAMLMetadata(w http.ResponseWriter, r *http.Request) {
	c, ok, err := s.loadConn(r.Context(), r.PathValue("connection"), "saml", false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	sp, err := saml.SP(s.samlConn(c), nil)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	md, err := saml.Metadata(sp)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.Write(md)
}

func (s *Service) handleSAMLStart(w http.ResponseWriter, r *http.Request) {
	c, ok, err := s.loadConn(r.Context(), r.PathValue("connection"), "saml", true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "")
		return
	}
	sp, err := saml.SP(s.samlConn(c), nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, reqID, err := saml.StartURL(sp, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The request ID alone is not enough: an attacker can start a login,
	// get a response for their own account and post it from the victim's
	// browser (login CSRF). The browser must also hold this secret, whose
	// hash is stored with the pending request.
	bind := session.NewSecret()
	if err := s.storeState(r.Context(), c, reqID, hex.EncodeToString(session.Hash(bind.Reveal())), ""); err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, s.samlBindCookie(c.id, bind.Reveal(), int(stateTTL.Seconds())))
	http.Redirect(w, r, u, http.StatusFound)
}

func (s *Service) samlBindCookie(conn, value string, maxAge int) *http.Cookie {
	c := &http.Cookie{Name: samlCookie, Value: value, Path: "/auth/saml/" + conn + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteNoneMode}
	if !s.secure() {
		c.SameSite = http.SameSiteLaxMode // browsers drop SameSite=None without Secure
	}
	return c
}

// replayCache records accepted assertion IDs per org in saml_replay.
type replayCache struct {
	s   *Service
	ctx context.Context
	org tenant.OrgID
}

func (rc replayCache) Consume(id string, exp time.Time) error {
	if max := time.Now().Add(24 * time.Hour); exp.After(max) || exp.IsZero() {
		exp = max
	}
	inserted := false
	err := rc.s.db.InTenant(tenant.WithOrg(rc.ctx, rc.org), func(ctx context.Context, tx store.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM saml_replay WHERE org_id = $1 AND expires_at < now()`, string(rc.org)); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `INSERT INTO saml_replay (org_id, assertion_id, expires_at) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, string(rc.org), id, exp)
		inserted = n == 1
		return err
	})
	if err != nil {
		return err
	}
	if !inserted {
		return crewsaml.ErrAssertionReplayed
	}
	return nil
}

func (s *Service) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 2*saml.MaxResponseBytes)
	if err := r.ParseForm(); err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	raw, err := saml.Decode(r.PostForm.Get("SAMLResponse"))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	irt, err := saml.InResponseTo(raw)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	c, ok, err := s.loadConn(ctx, r.PathValue("connection"), "saml", true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	var reqIDs []string
	if irt != "" {
		bind, _, ok, err := s.consumeState(ctx, c, irt)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok {
			s.loginFailed(r, c, "saml", errors.New("unknown or reused request id"))
			writeErr(w, http.StatusUnauthorized, "unauthorized", "")
			return
		}
		http.SetCookie(w, s.samlBindCookie(c.id, "", -1))
		ck, _ := r.Cookie(samlCookie)
		if ck == nil || !session.WellFormed(ck.Value) ||
			subtle.ConstantTimeCompare([]byte(hex.EncodeToString(session.Hash(ck.Value))), []byte(bind)) != 1 {
			s.loginFailed(r, c, "saml", errors.New("response for a login started in another browser"))
			writeErr(w, http.StatusUnauthorized, "unauthorized", "")
			return
		}
		reqIDs = []string{irt}
	} else if !c.cfg.AllowIDPInitiated {
		s.loginFailed(r, c, "saml", errors.New("idp-initiated login disabled"))
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	sp, err := saml.SP(s.samlConn(c), replayCache{s: s, ctx: ctx, org: c.org})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id, err := saml.Parse(sp, raw, reqIDs)
	if err != nil {
		s.loginFailed(r, c, "saml", err)
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	s.completeSSO(w, r, c, id.Email, session.ViaSAML)
}
