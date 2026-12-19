// Command niceday finds what coding agents leave behind, impounds it, and deletes it
// after a holding period.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	neturl "net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// version is set by the release build.
var version = "dev"

const usage = `Nice Day Repo: cleans up after coding agents.

  niceday scan  [folder...]         show what was left behind (read-only)
  niceday tow   [folder...] --yes   move abandoned items to the impound lot
                                    add --agents to also look in the folders where
                                    Claude Code, Cursor and Codex keep worktrees
  niceday lot                       list impounded items
  niceday release <id>              put an item back
  niceday crush --yes               delete items past the holding period

  niceday claim <path> --by <agent> [--ttl 24h] [--if-free]
                                    record that a path is in use (kept while claimed);
                                    --if-free: exit 3 if another owner holds it
  niceday done <path> [--by <agent> --if-owner]
                                    record that its owner has finished; --if-owner:
                                    exit 3 unless <agent> holds the live claim
  niceday claims                    list claims

  niceday mcp [folder...]           run an MCP server on stdin and stdout

  niceday daemon [folder...] [--every 1h] [--server URL]
                                    run unattended: scan on a schedule, propose tows,
                                    tow only what is approved (or --auto-tow)
  niceday daemon install|uninstall  write or remove a launchd agent or systemd user unit
  niceday ctl status|proposals|approve <id>|deny <id>|release <id>|pause|resume
                                    control a running daemon over its local socket

  niceday serve                     run the fleet server
  niceday node --server URL [folder...]
                                    scan on a schedule and report to the server
  niceday token add|list|revoke [name] [--role approver]
                                    manage node and approver tokens in the server's
                                    data folder

Run "niceday <command> -h" for options. Without --yes, tow and crush only show
what they would do.
`

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) < 2 {
		fmt.Print(usage)
		return
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "niceday:", err)
		var held *HeldError
		if errors.As(err, &held) {
			os.Exit(heldExit)
		}
		var ue *UsageError
		if errors.As(err, &ue) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

// UsageError is a command line that names too little to act on. The CLI exits
// with status 2 for it, as it does for a bad flag.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// parse allows flags before or after folder names.
func parse(f *flag.FlagSet, args []string) (pos []string) {
	for {
		f.Parse(args)
		if f.NArg() == 0 {
			return pos
		}
		pos = append(pos, f.Arg(0))
		args = f.Args()[1:]
	}
}

// synopsis is the first line of "niceday <command> -h".
var synopsis = map[string]string{
	"scan":    "scan [folder...] [--agents] [--all] [--json]",
	"tow":     "tow [folder...] [--agents] --yes",
	"lot":     "lot",
	"release": "release <id>",
	"crush":   "crush --yes",
	"claim":   "claim <path> --by <agent> [--ttl 24h] [--if-free]",
	"done":    "done <path> [--by <agent> --if-owner]",
	"claims":  "claims [--json]",
	"mcp":     "mcp [folder...]",
	"serve":   "serve [--addr 127.0.0.1:8484] [--data niceday-data] [--tls-cert f --tls-key f]",
	"node":    "node --server URL [--name n] [--allow-tow] [folder...]",
	"daemon":  "daemon [install] [folder...] [flags]  |  daemon uninstall",
}

// newFlags returns a flag set whose -h output starts with the command's synopsis.
func newFlags(cmd string) *flag.FlagSet {
	f := flag.NewFlagSet(cmd, flag.ExitOnError)
	f.Usage = func() {
		fmt.Fprintf(f.Output(), "usage: niceday %s\n\n", synopsis[cmd])
		f.PrintDefaults()
	}
	return f
}

func run(cmd string, args []string) error {
	f := newFlags(cmd)
	conf := f.String("config", "", "config file (default ~/.niceday/config.json)")
	switch cmd {
	case "scan", "tow":
		asJSON := f.Bool("json", false, "print JSON")
		all := f.Bool("all", false, "also show items that are kept")
		agents := f.Bool("agents", false, "also look for worktrees in agent homes (agent_homes in the config)")
		yes := false
		if cmd == "tow" {
			f.BoolVar(&yes, "yes", false, "move the items")
		}
		cfg, err := setup(conf, parse(f, args))
		if err != nil {
			return err
		}
		if *agents {
			cfg.ScanAgentHomes = true
		}
		s := newScanner(cfg)
		items := s.Scan(cfg.Roots)
		if yes {
			return towAll(s, Lot{cfg.Lot}, items)
		}
		return show(items, *asJSON, *all, cfg.ScanAgentHomes)
	case "lot", "release", "crush":
		yes := f.Bool("yes", false, "delete the items (crush only)")
		pos := parse(f, args)
		cfg, err := loadConfig(*conf)
		if err != nil {
			return err
		}
		return lotCommand(cmd, Lot{cfg.Lot}, cfg.Policy.LotDays, pos, *yes)
	case "claim", "done", "claims":
		by := f.String("by", "", "agent or session that uses the path")
		ttl := defaultClaimTTL
		var ifFree, ifOwner bool
		switch cmd {
		case "claim":
			f.DurationVar(&ttl, "ttl", defaultClaimTTL, "how long the claim lasts; claim again to renew")
			f.BoolVar(&ifFree, "if-free", false, "claim only if no other owner holds a live claim on the path (exit 3 if one does)")
		case "done":
			f.BoolVar(&ifOwner, "if-owner", false, "mark done only if --by holds the live claim on the path (exit 3 otherwise)")
		}
		asJSON := f.Bool("json", false, "print JSON")
		pos := parse(f, args)
		return claimsCommand(cmd, pos, *by, ttl, *asJSON, ifFree, ifOwner)
	case "mcp":
		cfg, err := setup(conf, parse(f, args))
		if err != nil {
			return err
		}
		m, err := newMCP(cfg)
		if err != nil {
			return err
		}
		log.SetOutput(os.Stderr)
		log.Printf("niceday mcp: folders %s", strings.Join(m.folders, ", "))
		return m.serve(os.Stdin, os.Stdout)
	case "serve":
		addr := f.String("addr", "127.0.0.1:8484", "listen address")
		data := f.String("data", "niceday-data", "data folder")
		cert := f.String("tls-cert", "", "TLS certificate file (PEM); serves HTTPS with --tls-key")
		key := f.String("tls-key", "", "TLS private key file (PEM)")
		parse(f, args)
		if (*cert == "") != (*key == "") {
			return fmt.Errorf("--tls-cert and --tls-key go together")
		}
		token, err := token()
		if err != nil {
			return err
		}
		s, err := newServer(*data, token)
		if err != nil {
			return err
		}
		h := newHTTPServer(*addr, s.handler())
		if *cert != "" {
			log.Printf("listening on https://%s", *addr)
			return h.ListenAndServeTLS(*cert, *key)
		}
		if !loopback(*addr) {
			fmt.Fprintf(os.Stderr, "niceday: WARNING: serving plain HTTP on %s, which is not a loopback address.\n"+
				"Tokens and reports will cross the network unencrypted unless a proxy in front terminates TLS.\n"+
				"Use --tls-cert and --tls-key to serve HTTPS.\n", *addr)
		}
		log.Printf("listening on http://%s", *addr)
		return h.ListenAndServe()
	case "token":
		return tokenCommand(args)
	case "daemon":
		return daemonCommand(args)
	case "ctl":
		return ctlCommand(args)
	case "node":
		host, _ := os.Hostname()
		url := f.String("server", "", "fleet server URL")
		name := f.String("name", host, "node name (must match the node token's name, if it has one)")
		every := f.Duration("every", 15*time.Minute, "time between scans")
		once := f.Bool("once", false, "run one cycle and exit")
		allow := f.Bool("allow-tow", false, "let the server's policy turn on towing here")
		ca := f.String("ca-cert", "", "trust only the CA certificates in this PEM file (for a private CA)")
		cfg, err := setup(conf, parse(f, args))
		if err != nil {
			return err
		}
		token, err := token()
		if err != nil {
			return err
		}
		if *url == "" {
			return fmt.Errorf("--server is required")
		}
		if !nodeName.MatchString(*name) {
			return fmt.Errorf("invalid node name %q; set --name", *name)
		}
		if *every < time.Second {
			return fmt.Errorf("--every must be at least 1s")
		}
		if u, err := neturl.Parse(*url); err == nil && u.Scheme == "http" && !loopback(u.Host) {
			fmt.Fprintf(os.Stderr, "niceday: WARNING: %s is plain HTTP; the token is sent unencrypted.\n", *url)
		}
		client, err := newClient(*ca)
		if err != nil {
			return err
		}
		n := &node{cfg: cfg, name: *name, server: *url, token: token, allowTow: *allow, client: client}
		if *once {
			return n.cycle()
		}
		n.run(*every)
		return nil
	case "version", "--version":
		fmt.Println("niceday", version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q; run niceday help", cmd)
}

// loopback reports whether a listen address or URL host only reaches this machine.
// An empty host (":8484") listens on every interface, so it is not loopback.
func loopback(hostport string) bool {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func tokenCommand(args []string) error {
	const u = "usage: niceday token add|list|revoke [name] [--role approver] [--replace] [--dir data-folder]"
	if len(args) == 0 {
		return fmt.Errorf("%s", u)
	}
	sub := args[0]
	f := flag.NewFlagSet("token "+sub, flag.ExitOnError)
	var dir string
	f.StringVar(&dir, "dir", "niceday-data", "the server's data folder")
	f.StringVar(&dir, "data", "niceday-data", "same as --dir")
	replace := f.Bool("replace", false, "add: replace a token of the other role that has the same name")
	role := f.String("role", "", `add: "approver" for a person who may view the dashboard and approve or deny proposals`)
	pos := parse(f, args[1:])
	switch {
	case sub == "add" && len(pos) == 1:
		secret, replaced, err := addTokenRole(dir, pos[0], *role, *replace)
		if err != nil {
			return err
		}
		if replaced {
			fmt.Fprintf(os.Stderr, "The previous token for %s no longer works.\n", pos[0])
		}
		if *role == "approver" {
			fmt.Fprintf(os.Stderr, "Approver token for %s. It is shown once. Use it as the password when the dashboard asks; it can read and approve or deny, nothing else:\n", pos[0])
		} else {
			fmt.Fprintf(os.Stderr, "Token for node %s. It is shown once; set it as NICEDAY_TOKEN on that node and run it with --name %s:\n", pos[0], pos[0])
		}
		fmt.Println(secret)
		return nil
	case sub == "list" && len(pos) == 0:
		tf, err := readTokens(dir)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tROLE\tCREATED")
		for _, t := range tf.Tokens {
			r := t.Role
			if r == "" {
				r = "node"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", t.Node, r, t.Created.Format(time.RFC3339))
		}
		w.Flush()
		return nil
	case sub == "revoke" && len(pos) == 1:
		if err := revokeToken(dir, pos[0]); err != nil {
			return err
		}
		fmt.Printf("revoked the token for %s\n", pos[0])
		return nil
	}
	return fmt.Errorf("%s", u)
}

func token() (string, error) {
	t := os.Getenv("NICEDAY_TOKEN")
	if len(t) < 16 {
		return "", fmt.Errorf("set NICEDAY_TOKEN to a secret of at least 16 characters")
	}
	return t, nil
}

func setup(conf *string, folders []string) (Config, error) {
	cfg, err := loadConfig(*conf)
	if err != nil {
		return cfg, err
	}
	if len(folders) > 0 {
		cfg.Roots = folders
	}
	if len(cfg.Roots) == 0 {
		cfg.Roots = []string{"."}
	}
	for _, r := range cfg.Roots {
		if _, err := os.Stat(r); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

func show(items []Item, asJSON, all, agents bool) error {
	totals := tally(items)
	list := []Item{}
	for _, it := range items {
		if all || it.Verdict != "keep" {
			list = append(list, it)
		}
	}
	order := map[string]int{"tow": 0, "review": 1, "keep": 2}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Verdict != b.Verdict {
			return order[a.Verdict] < order[b.Verdict]
		}
		return a.Bytes > b.Bytes
	})
	if asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		return e.Encode(list)
	}
	// The agent column appears only when some item has a known agent.
	byAgent := false
	for _, it := range list {
		byAgent = byAgent || it.Agent != ""
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if len(list) > 0 {
		if byAgent {
			fmt.Fprintln(w, "VERDICT\tKIND\tAGENT\tSIZE\tLAST USED\tITEM\tREASON")
		} else {
			fmt.Fprintln(w, "VERDICT\tKIND\tSIZE\tLAST USED\tITEM\tREASON")
		}
	}
	for _, it := range list {
		kind := it.Kind
		if byAgent {
			a := shortAgent(it.Agent)
			if a == "" {
				a = "-"
			}
			kind += "\t" + a
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", it.Verdict, kind, size(it.Bytes), ago(it.Last), label(it), it.Reason)
	}
	w.Flush()
	t, r := totals["tow"], totals["review"]
	fmt.Printf("\n%d to tow (%s), %d to review (%s), %d kept.\n", t.Count, size(t.Bytes), r.Count, size(r.Bytes), totals["keep"].Count)
	if t.Count > 0 {
		if agents {
			fmt.Println("Run niceday tow --yes --agents with the same folders to impound them.")
		} else {
			fmt.Println("Run niceday tow --yes with the same folders to impound them.")
		}
	} else if r.Count == 0 {
		fmt.Println("Nothing to tow. Have a nice day.")
	}
	return nil
}

func towAll(s *Scanner, lot Lot, items []Item) error {
	unlock, err := lot.lock()
	if err != nil {
		return err
	}
	defer unlock()
	n, failed, bytes := 0, 0, int64(0)
	for _, it := range items {
		if it.Verdict != "tow" {
			continue
		}
		e, err := lot.Tow(s, it)
		if err != nil {
			fmt.Printf("not towed  %s: %v\n", label(it), err)
			failed++
			continue
		}
		fmt.Printf("towed  %s  %s  %s\n", e.ID, size(e.Item.Bytes), label(it))
		n++
		bytes += e.Item.Bytes
	}
	if n > 0 {
		fmt.Println("\n\"They took my worktree!?\"")
	}
	fmt.Printf("\n%d towed (%s). To undo: niceday release <id>. Have a nice day.\n", n, size(bytes))
	if failed > 0 {
		return fmt.Errorf("%d items were not towed", failed)
	}
	return nil
}

func lotCommand(cmd string, lot Lot, days int, pos []string, yes bool) error {
	if cmd == "lot" {
		es, err := lot.Entries()
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		var total int64
		for _, e := range es {
			fmt.Fprintf(w, "%s\t%s\t%s\ttowed %s\t%s\n", e.ID, e.Item.Kind, size(e.Item.Bytes), ago(e.Towed), label(e.Item))
			total += e.Item.Bytes
		}
		w.Flush()
		fmt.Printf("%d items, %s. Held for %d days.\n", len(es), size(total), days)
		return nil
	}
	unlock, err := lot.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if cmd == "release" {
		if len(pos) != 1 {
			return fmt.Errorf("usage: niceday release <id>")
		}
		e, err := lot.Release(pos[0])
		if err == nil {
			fmt.Printf("released %s\n", label(e.Item))
		}
		return err
	}
	es, err := lot.Expired(days)
	if err != nil {
		return err
	}
	for _, e := range es {
		if yes {
			if err := lot.Crush(e); err != nil {
				return err
			}
		}
		fmt.Printf("%s  %s  %s\n", e.ID, size(e.Item.Bytes), label(e.Item))
	}
	if yes {
		fmt.Printf("%d items deleted.\n", len(es))
	} else {
		fmt.Printf("%d items are past %d days. Add --yes to delete them permanently.\n", len(es), days)
	}
	return nil
}

func label(it Item) string {
	if it.Kind == "branch" {
		return it.Repo + " branch " + it.Branch
	}
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(it.Path, h+"/") {
		return "~" + it.Path[len(h):]
	}
	return it.Path
}

func size(b int64) string {
	switch {
	case b >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(b)/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(b)/1e6)
	case b >= 1e3:
		return fmt.Sprintf("%.0f KB", float64(b)/1e3)
	}
	return fmt.Sprintf("%d B", b)
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case t.IsZero():
		return "unknown"
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
