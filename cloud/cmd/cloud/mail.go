// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// newMailer picks the identity mailer (D-9):
//
//   - NICEDAY_SMTP_ADDR set: SMTP (host:port). Port 465 is implicit TLS; any
//     other port must offer STARTTLS unless the host is loopback.
//     NICEDAY_SMTP_FROM is the sender, NICEDAY_SMTP_USER and
//     NICEDAY_SMTP_PASSWORD_SECRET (a secret name) enable AUTH PLAIN.
//   - else NICEDAY_MAIL_FILE set: the dev mailer appends each message to that
//     file (mode 0600) and logs nothing. For compose and tests.
//   - else: messages are dropped with a warning that never contains the body.
//
// No mailer ever logs a message body: it holds a live sign-in link.
func newMailer(ctx context.Context, c config, p cloud.Provider, log *slog.Logger) (identity.Mailer, error) {
	switch {
	case c.SMTPAddr != "":
		host, port, err := net.SplitHostPort(c.SMTPAddr)
		if err != nil || host == "" || port == "" {
			return nil, errors.New("NICEDAY_SMTP_ADDR must be host:port")
		}
		from, err := mail.ParseAddress(c.SMTPFrom)
		if err != nil {
			return nil, errors.New("NICEDAY_SMTP_FROM must be an email address")
		}
		m := &smtpMailer{addr: c.SMTPAddr, host: host, implicitTLS: port == "465", from: from.Address, user: c.SMTPUser}
		if c.SMTPUser != "" {
			if m.pass, err = secret(ctx, p, c.SMTPPasswordSecret, "NICEDAY_SMTP_PASSWORD_SECRET"); err != nil {
				return nil, err
			}
		}
		return m, nil
	case c.MailFile != "":
		if err := os.MkdirAll(filepath.Dir(c.MailFile), 0o700); err != nil {
			return nil, fmt.Errorf("NICEDAY_MAIL_FILE: %w", err)
		}
		return &fileMailer{path: c.MailFile}, nil
	}
	if c.noMail {
		return dropMailer{log: log}, nil
	}
	if c.hosted() {
		log.Warn("no mailer configured (NICEDAY_SMTP_ADDR or NICEDAY_MAIL_FILE): sign-in and signup links are not sent")
	} else {
		log.Warn("no mailer configured (NICEDAY_SMTP_ADDR): after /setup, sign-in needs SSO; magic links, invites and break-glass links are not sent")
	}
	return dropMailer{log: log}, nil
}

// header refuses values that could inject headers.
func header(v string) (string, error) {
	if strings.ContainsAny(v, "\r\n") {
		return "", errors.New("mail: newline in header")
	}
	return v, nil
}

func render(from string, m identity.Message) ([]byte, error) {
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return nil, errors.New("mail: bad recipient")
	}
	subj, err := header(m.Subject)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 12)
	rand.Read(id)
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@niceday>\r\n",
		from, to.Address, subj, time.Now().UTC().Format(time.RFC1123Z), hex.EncodeToString(id))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(m.Body.Reveal(), "\n", "\r\n"))
	return b.Bytes(), nil
}

type smtpMailer struct {
	addr, host  string
	implicitTLS bool
	from, user  string
	pass        redact.Secret
}

func (s *smtpMailer) Send(ctx context.Context, m identity.Message) error {
	msg, err := render(s.from, m)
	if err != nil {
		return err
	}
	to, _ := mail.ParseAddress(m.To)
	d := net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	tc := &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}
	if s.implicitTLS {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: tc}).DialContext(ctx, "tcp", s.addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", s.addr)
	}
	if err != nil {
		return fmt.Errorf("smtp: connect %s: %w", s.addr, unwrapOr(err))
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp: hello: %w", err)
	}
	defer c.Close()
	if !s.implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tc); err != nil {
				return fmt.Errorf("smtp: starttls: %w", err)
			}
		} else if !loopback(s.host) {
			return errors.New("smtp: server does not offer STARTTLS; refusing to send a sign-in link in plaintext")
		}
	}
	if s.user != "" {
		if err := c.Auth(smtp.PlainAuth("", s.user, s.pass.Reveal(), s.host)); err != nil {
			return errors.New("smtp: authentication failed")
		}
	}
	if err := c.Mail(s.from); err != nil {
		return fmt.Errorf("smtp: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("smtp: RCPT TO refused")
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return errors.New("smtp: write failed")
	}
	if err := w.Close(); err != nil {
		return errors.New("smtp: message refused")
	}
	return c.Quit()
}

// fileMailer is the dev mailer: it appends messages to a file and logs nothing.
type fileMailer struct {
	mu   sync.Mutex
	path string
}

func (f *fileMailer) Send(_ context.Context, m identity.Message) error {
	msg, err := render("niceday@localhost", m)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	fh, err := os.OpenFile(f.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("mail file: %w", unwrapOr(err))
	}
	defer fh.Close()
	msg = append(bytes.ReplaceAll(msg, []byte("\r\n"), []byte("\n")), "\n.\n"...)
	_, err = fh.Write(msg)
	return err
}

// unwrapOr drops the outer layer of err (an *OpError or *PathError that
// repeats the address or path) but never returns nil.
func unwrapOr(err error) error {
	if u := errors.Unwrap(err); u != nil {
		return u
	}
	return err
}

type dropMailer struct{ log *slog.Logger }

func (d dropMailer) Send(ctx context.Context, m identity.Message) error {
	d.log.WarnContext(ctx, "no mailer configured; email not sent", "subject", m.Subject)
	return nil
}
