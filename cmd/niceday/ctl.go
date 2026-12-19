package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

// The daemon's local control API: HTTP with JSON bodies on a unix socket,
// ~/.niceday/niceday.sock. Access is controlled by the file system: the socket's
// folder must belong to this user and be closed to everyone else (0700), and the
// socket itself is 0600. Anyone who can connect is this user (or root). On Linux
// each connection's peer user ID is also checked (SO_PEERCRED), so the socket stays
// closed to others even if its folder is opened up later.

func defaultSocket() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".niceday", "niceday.sock")
}

// privateDir checks that dir belongs to this user and that no one else can enter it.
func privateDir(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is open to other users (mode %v); run chmod 700 %s", dir, st.Mode().Perm(), dir)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	return nil
}

// listenControl opens the control socket. It refuses if a daemon already answers
// there, or if the socket's folder is not private.
func listenControl(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("a niceday daemon is already running (%s answers)", path)
		}
		os.Remove(path) // left by a daemon that did not exit cleanly
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return peerListener{l}, nil
}

// peerListener drops connections from other users where the peer's user ID can be
// read. Root is let through: it can read and change the lot anyway.
type peerListener struct{ net.Listener }

func (pl peerListener) Accept() (net.Conn, error) {
	for {
		c, err := pl.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if peerAllowed(c) {
			return c, nil
		}
		uid, _ := peerUID(c)
		log.Printf("control socket: refused a connection from uid %d", uid)
		c.Close()
	}
}

// peerAllowed reports whether c comes from this user or root.
func peerAllowed(c net.Conn) bool {
	if !peerCheck {
		return true
	}
	uid, ok := peerUID(c)
	return ok && (uid == os.Getuid() || uid == 0)
}

func whoami() string {
	if u, err := user.Current(); err == nil {
		return "local:" + u.Username
	}
	return fmt.Sprintf("local:uid%d", os.Getuid())
}

func (d *daemon) controlHandler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, d.status()) })
	m.HandleFunc("GET /v1/proposals", func(w http.ResponseWriter, r *http.Request) {
		ps, err := d.proposals(r.URL.Query().Get("all") != "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, ps)
	})
	type idBody struct {
		ID string `json:"id"`
		By string `json:"by"`
	}
	read := func(w http.ResponseWriter, r *http.Request) (idBody, bool) {
		var b idBody
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return b, false
		}
		return b, true
	}
	by := func(b idBody) string {
		if b.By != "" {
			return whoami() + "(" + trunc(b.By, 64) + ")"
		}
		return whoami()
	}
	for _, decision := range []string{"approve", "deny"} {
		m.HandleFunc("POST /v1/"+decision, func(w http.ResponseWriter, r *http.Request) {
			b, ok := read(w, r)
			if !ok {
				return
			}
			p, err := d.approveNow(b.ID, decision, by(b))
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			writeJSON(w, p.view())
		})
	}
	m.HandleFunc("POST /v1/release", func(w http.ResponseWriter, r *http.Request) {
		b, ok := read(w, r)
		if !ok {
			return
		}
		e, err := d.release(b.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, map[string]any{"released": label(e.Item), "id": e.ID, "kind": e.Item.Kind})
	})
	for _, act := range []string{"pause", "resume"} {
		m.HandleFunc("POST /v1/"+act, func(w http.ResponseWriter, r *http.Request) {
			b, ok := read(w, r)
			if !ok {
				return
			}
			if err := d.setPaused(act == "pause", by(b)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, d.status())
		})
	}
	m.HandleFunc("POST /v1/scan", func(w http.ResponseWriter, r *http.Request) {
		d.poke()
		writeJSON(w, map[string]string{"scan": "started"})
	})
	return m
}

// serveControl serves the control API on l until ctx ends.
func (d *daemon) serveControl(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: d.controlHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	err := srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func ctlClient(sock string) *http.Client {
	return &http.Client{
		// An approve scans again before towing, which can take a while.
		Timeout: 30 * time.Minute,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", sock)
		}},
	}
}

// ctlCall sends one request to the daemon and decodes the JSON reply into out.
func ctlCall(sock, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, "http://niceday"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := ctlClient(sock).Do(req)
	if err != nil {
		return fmt.Errorf("is the daemon running? %w", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode/100 != 2 {
		return errors.New(strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

const ctlUsage = `usage: niceday ctl [--socket path] [--json] <command>

  status            what the daemon is doing
  proposals [--all] tow proposals waiting for approval
  approve <id>      tow a proposed item, if a fresh check still says tow
  deny <id>         drop a proposal; the item is not proposed again until it expires
  release <lot-id>  put an impounded item back
  pause | resume    stop or restart tows (paused = observe only)
  scan              run a cycle now`

func ctlCommand(args []string) error {
	f := flag.NewFlagSet("ctl", flag.ExitOnError)
	sock := f.String("socket", defaultSocket(), "the daemon's control socket")
	asJSON := f.Bool("json", false, "print JSON")
	all := f.Bool("all", false, "proposals: also list decided and expired ones")
	by := f.String("by", "", "who is acting, for the audit log (such as an agent name)")
	f.Usage = func() { fmt.Fprintln(os.Stderr, ctlUsage) }
	pos := parse(f, args)
	if len(pos) == 0 {
		return errors.New(ctlUsage)
	}
	cmd, rest := pos[0], pos[1:]
	print := func(v any) {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.Encode(v)
	}
	switch {
	case cmd == "status" && len(rest) == 0:
		var st daemonStatus
		if err := ctlCall(*sock, "GET", "/v1/status", nil, &st); err != nil {
			return err
		}
		if *asJSON {
			print(st)
			return nil
		}
		mode := "approve (tows only what is approved)"
		if st.AutoTow {
			mode = "auto-tow"
		}
		if st.Paused {
			mode = "paused by " + st.PausedBy + " (observe only)"
		}
		fmt.Printf("niceday daemon %s, up since %s\n", st.Version, st.Since.Local().Format(time.RFC3339))
		fmt.Printf("mode:      %s\n", mode)
		fmt.Printf("folders:   %s, every %s\n", strings.Join(st.Folders, ", "), st.Every)
		if st.Server != "" {
			fmt.Printf("server:    %s\n", st.Server)
		}
		if st.Last.Cycles > 0 {
			t, r := st.Last.Totals["tow"], st.Last.Totals["review"]
			fmt.Printf("last scan: %s: %d to tow (%s), %d to review, %d towed, %d crushed\n", ago(st.Last.Finished),
				t.Count, size(t.Bytes), r.Count, st.Last.Towed, st.Last.Crushed)
			if st.Last.Error != "" {
				fmt.Printf("error:     %s\n", st.Last.Error)
			}
		} else {
			fmt.Println("last scan: none yet")
		}
		fmt.Printf("proposals: %d waiting (niceday ctl proposals)\n", st.Pending)
		return nil
	case cmd == "proposals" && len(rest) == 0:
		q := "/v1/proposals"
		if *all {
			q += "?all=1"
		}
		var ps []ProposalView
		if err := ctlCall(*sock, "GET", q, nil, &ps); err != nil {
			return err
		}
		if *asJSON {
			print(ps)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tSTATE\tKIND\tSIZE\tLAST USED\tEXPIRES\tITEM")
		for _, p := range ps {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.State, p.Kind, size(p.Bytes), ago(p.LastUsed),
				p.Expires.Local().Format("Jan 2 15:04"), p.Display)
		}
		w.Flush()
		if len(ps) == 0 {
			fmt.Println("No proposals.")
		}
		return nil
	case (cmd == "approve" || cmd == "deny" || cmd == "release") && len(rest) == 1:
		var out map[string]any
		if err := ctlCall(*sock, "POST", "/v1/"+cmd, map[string]string{"id": rest[0], "by": *by}, &out); err != nil {
			return err
		}
		if *asJSON {
			print(out)
			return nil
		}
		switch cmd {
		case "release":
			fmt.Printf("released %v\n", out["released"])
		default:
			fmt.Printf("%s: %v %v\n", out["state"], out["kind"], out["display"])
			if out["state"] == "not-towed" {
				return errors.New("the item was not towed; it changed since it was proposed")
			}
		}
		return nil
	case (cmd == "pause" || cmd == "resume" || cmd == "scan") && len(rest) == 0:
		if err := ctlCall(*sock, "POST", "/v1/"+cmd, map[string]string{"by": *by}, nil); err != nil {
			return err
		}
		fmt.Println(cmd + ": ok")
		return nil
	}
	return errors.New(ctlUsage)
}
