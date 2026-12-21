// Command niceday finds what coding agents leave behind, impounds it, and deletes it
// after a holding period.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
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
  niceday lot                       list impounded items
  niceday release <id>              put an item back
  niceday crush --yes               delete items past the holding period
  niceday crush --yes --disk-limit 75
                                    also delete held items early, oldest first,
                                    while the disk is more than 75% full

  niceday serve                     run the fleet server
  niceday node --server URL [folder...]
                                    scan on a schedule and report to the server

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
		os.Exit(1)
	}
}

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

func run(cmd string, args []string) error {
	f := flag.NewFlagSet(cmd, flag.ExitOnError)
	conf := f.String("config", "", "config file (default ~/.niceday/config.json)")
	switch cmd {
	case "scan", "tow":
		asJSON := f.Bool("json", false, "print JSON")
		all := f.Bool("all", false, "also show items that are kept")
		yes := false
		if cmd == "tow" {
			f.BoolVar(&yes, "yes", false, "move the items")
		}
		cfg, err := setup(conf, parse(f, args))
		if err != nil {
			return err
		}
		s := newScanner(cfg)
		items := s.Scan(cfg.Roots)
		if yes {
			return towAll(s, Lot{cfg.Lot}, items)
		}
		return show(items, *asJSON, *all)
	case "lot", "release", "crush":
		yes := f.Bool("yes", false, "delete the items (crush only)")
		limit := f.Int("disk-limit", 0, diskLimitHelp+" (crush only)")
		pos := parse(f, args)
		cfg, err := loadConfig(*conf)
		if err != nil {
			return err
		}
		if err := cfg.setDiskLimit(*limit); err != nil {
			return err
		}
		return lotCommand(cmd, Lot{cfg.Lot}, cfg, pos, *yes)
	case "serve":
		addr := f.String("addr", "127.0.0.1:8484", "listen address")
		data := f.String("data", "niceday-data", "data folder")
		parse(f, args)
		token, err := token()
		if err != nil {
			return err
		}
		s, err := newServer(*data, token)
		if err != nil {
			return err
		}
		log.Printf("listening on http://%s", *addr)
		h := &http.Server{Addr: *addr, Handler: s.handler(), ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
		return h.ListenAndServe()
	case "node":
		host, _ := os.Hostname()
		url := f.String("server", "", "fleet server URL")
		name := f.String("name", host, "node name")
		every := f.Duration("every", 15*time.Minute, "time between scans")
		once := f.Bool("once", false, "run one cycle and exit")
		allow := f.Bool("allow-tow", false, "let the server's policy turn on towing here")
		limit := f.Int("disk-limit", 0, diskLimitHelp)
		cfg, err := setup(conf, parse(f, args))
		if err != nil {
			return err
		}
		if err := cfg.setDiskLimit(*limit); err != nil {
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
		n := &node{cfg: cfg, name: *name, server: *url, token: token, allowTow: *allow,
			client: &http.Client{Timeout: 30 * time.Second}}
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

func show(items []Item, asJSON, all bool) error {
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
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if len(list) > 0 {
		fmt.Fprintln(w, "VERDICT\tKIND\tSIZE\tLAST USED\tITEM\tREASON")
	}
	for _, it := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", it.Verdict, it.Kind, size(it.Bytes), ago(it.Last), label(it), it.Reason)
	}
	w.Flush()
	t, r := totals["tow"], totals["review"]
	fmt.Printf("\n%d to tow (%s), %d to review (%s), %d kept.\n", t.Count, size(t.Bytes), r.Count, size(r.Bytes), totals["keep"].Count)
	if t.Count > 0 {
		fmt.Println("Run niceday tow --yes with the same folders to impound them.")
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

const diskLimitHelp = "percent full; above it, held items are deleted early, oldest first, never before 1 day"

func lotCommand(cmd string, lot Lot, cfg Config, pos []string, yes bool) error {
	days := cfg.Policy.LotDays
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
	if cfg.DiskLimit == 0 {
		return nil
	}
	used, err := diskUsed(lot.dir)
	if err != nil {
		return err
	}
	if used <= cfg.DiskLimit {
		fmt.Printf("Disk is %d%% full, at or under the %d%% limit. Nothing deleted early.\n", used, cfg.DiskLimit)
		return nil
	}
	if !yes {
		early, err := lot.Early()
		if err != nil {
			return err
		}
		early = early[min(len(es), len(early)):] // the expired ones are listed above
		for _, e := range early {
			fmt.Printf("%s  %s  %s\n", e.ID, size(e.Item.Bytes), label(e.Item))
		}
		fmt.Printf("Disk is %d%% full, over the %d%% limit. With --yes, these %d items are deleted early, oldest first, until the disk is under the limit.\n",
			used, cfg.DiskLimit, len(early))
		return nil
	}
	n := 0
	err = lot.CrushForSpace(cfg.DiskLimit, func(e Entry) {
		fmt.Printf("%s  %s  %s\n", e.ID, size(e.Item.Bytes), label(e.Item))
		n++
	})
	if after, e2 := diskUsed(lot.dir); e2 == nil {
		fmt.Printf("%d items deleted early. Disk was %d%% full, now %d%% (limit %d%%).\n", n, used, after, cfg.DiskLimit)
	}
	return err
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
