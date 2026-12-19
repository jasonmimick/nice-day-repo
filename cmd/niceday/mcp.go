package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"
)

// The MCP server speaks JSON-RPC 2.0 over stdio: one JSON message per line on stdin,
// one per line on stdout. Nothing else may be written to stdout; logs go to stderr.
// See https://modelcontextprotocol.io/specification.

// mcpVersions are the protocol versions this server accepts, newest first.
var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const mcpInstructions = `niceday finds what coding agents leave behind (worktrees, temp folders, scratch files, merged agent branches) in a fixed set of folders.
Call scan to see each item's verdict: tow (safe to impound), review (a person must look), keep (in use or recent).
tow moves items to a reversible impound lot; release puts one back. Items with verdict review cannot be towed here.
Call claim on a worktree or folder when you start using it and done when you finish, so it is not towed while you work.
Nothing here deletes data permanently.`

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpServer struct {
	cfg     Config
	folders []string // resolved; fixed for the life of the server
}

func newMCP(cfg Config) (*mcpServer, error) {
	m := &mcpServer{cfg: cfg}
	for _, r := range cfg.Roots {
		p, err := resolvePath(r)
		if err != nil {
			return nil, err
		}
		m.folders = append(m.folders, p)
	}
	m.cfg.Roots = m.folders
	return m, nil
}

func (m *mcpServer) serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<16)
	w := bufio.NewWriter(out)
	for {
		line, err := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			if reply := m.handle(line); reply != nil {
				b, _ := json.Marshal(reply)
				w.Write(append(b, '\n'))
				if ferr := w.Flush(); ferr != nil {
					return ferr
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// handle returns the reply to one message, or nil for notifications and responses.
func (m *mcpServer) handle(line []byte) *rpcReply {
	null := json.RawMessage("null")
	if !json.Valid(line) {
		return &rpcReply{JSONRPC: "2.0", ID: null, Error: &rpcError{-32700, "parse error"}}
	}
	var msg rpcMsg
	if err := json.Unmarshal(line, &msg); err != nil {
		// Valid JSON that is not an object, such as a batch array.
		return &rpcReply{JSONRPC: "2.0", ID: null, Error: &rpcError{-32600, "invalid request: " + err.Error()}}
	}
	if len(msg.ID) == 0 || string(msg.ID) == "null" {
		// Notifications (initialized, cancelled, ...) need no answer.
		return nil
	}
	if c := msg.ID[0]; c != '"' && c != '-' && (c < '0' || c > '9') {
		return &rpcReply{JSONRPC: "2.0", ID: null, Error: &rpcError{-32600, "invalid request: id must be a string or a number"}}
	}
	if msg.Method == "" {
		if len(msg.Result) > 0 || len(msg.Error) > 0 {
			return nil // a response to a request we never send
		}
		return &rpcReply{JSONRPC: "2.0", ID: msg.ID, Error: &rpcError{-32600, "invalid request: no method"}}
	}
	reply := &rpcReply{JSONRPC: "2.0", ID: msg.ID}
	if msg.JSONRPC != "2.0" {
		reply.Error = &rpcError{-32600, `invalid request: jsonrpc must be "2.0"`}
		return reply
	}
	var err *rpcError
	switch msg.Method {
	case "initialize":
		reply.Result, err = m.initialize(msg.Params)
	case "ping":
		reply.Result = struct{}{}
	case "tools/list":
		reply.Result = map[string]any{"tools": mcpTools}
	case "tools/call":
		reply.Result, err = m.call(msg.Params)
	default:
		err = &rpcError{-32601, "method not found: " + msg.Method}
	}
	reply.Error = err
	if err != nil {
		reply.Result = nil
	}
	return reply
}

func (m *mcpServer) initialize(params json.RawMessage) (any, *rpcError) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params: " + err.Error()}
		}
	}
	v := mcpVersions[0]
	for _, s := range mcpVersions {
		if s == p.ProtocolVersion {
			v = s
		}
	}
	return map[string]any{
		"protocolVersion": v,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": "niceday", "title": "Nice Day Repo", "version": version},
		"instructions":    mcpInstructions,
	}, nil
}

type mcpTool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func hints(readOnly, destructive, idempotent bool) map[string]any {
	h := map[string]any{"readOnlyHint": readOnly, "openWorldHint": false}
	if !readOnly {
		h["destructiveHint"] = destructive
		h["idempotentHint"] = idempotent
	}
	return h
}

// There is deliberately no crush tool: an agent can never delete permanently here.
var mcpTools = []mcpTool{
	{"scan", "Scan for leftovers",
		"List what coding agents left behind in the server's folders, each with a verdict (tow, review, keep) and the reason. Read-only.",
		schema(map[string]any{
			"folders": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Limit the scan to these folders; each must be inside the server's folders. Default: all of them."},
			"all": map[string]any{"type": "boolean", "description": "Also list items that are kept. Default false."},
		}), hints(true, false, true)},
	{"lot", "List the impound lot",
		"List items in the impound lot that came from the server's folders, with the id to pass to release. Read-only.",
		schema(map[string]any{}), hints(true, false, true)},
	{"claim", "Claim a path",
		"Record that an agent is using a path, so it and everything under it are kept until the claim expires. Claim again to renew. With if_free, a live claim by another owner is left alone and the call fails with \"held by <owner>\".",
		schema(map[string]any{
			"path": str("Absolute path of a worktree or folder inside the server's folders"),
			"by":   str("Name of the agent or session that uses the path"),
			"ttl":  str(`How long the claim lasts, as a Go duration such as "24h" or "90m". Default 24h, at most 720h.`),
			"if_free": map[string]any{"type": "boolean",
				"description": "Claim only if no other owner holds a live claim on the path (an expired claim, a done record or your own claim are fine). Checked and written atomically. Default false."},
		}, "path", "by"), hints(false, false, true)},
	{"done", "Mark a path done",
		"Record that the owner has finished with a path. It can then be towed after 1 hour idle instead of the usual idle time; every safety check still applies. With if_owner, the path is marked done only if by holds its live claim.",
		schema(map[string]any{
			"path": str("Absolute path inside the server's folders"),
			"by":   str("Name of the agent or session that finished (optional; required with if_owner)"),
			"if_owner": map[string]any{"type": "boolean",
				"description": "Mark done only if by holds the live claim on the path; otherwise nothing changes and the call fails. Checked and written atomically. Default false."},
		}, "path"), hints(false, false, true)},
	{"tow", "Tow items to the impound lot",
		"Move items from a scan into the impound lot. Each item is checked again first; only items whose verdict is tow are moved, and items needing review are refused. Undo with release.",
		schema(map[string]any{
			"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Paths of items as returned by scan (worktrees, temp folders, scratch files)"},
			"branches": map[string]any{"type": "array", "description": "Branches as returned by scan",
				"items": schema(map[string]any{"repo": str("Repository path"), "branch": str("Branch name")}, "repo", "branch")},
		}), hints(false, true, false)},
	{"release", "Release an item from the lot",
		"Put an impounded item back where it was.",
		schema(map[string]any{"id": str("Lot entry id, as returned by tow or lot")}, "id"), hints(false, false, false)},
}

type toolResult struct {
	Content           []map[string]string `json:"content"`
	StructuredContent any                 `json:"structuredContent,omitempty"`
	IsError           bool                `json:"isError"`
}

func result(v any, isError bool) toolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return toolResult{Content: []map[string]string{{"type": "text", "text": string(b)}}, StructuredContent: v, IsError: isError}
}

func failure(err error) toolResult {
	return toolResult{Content: []map[string]string{{"type": "text", "text": err.Error()}}, IsError: true}
}

func (m *mcpServer) call(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{-32602, "invalid params: " + err.Error()}
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	type handler func(json.RawMessage) (any, error)
	tools := map[string]handler{"scan": m.scan, "lot": m.lot, "claim": m.claim, "done": m.done, "tow": m.tow, "release": m.release}
	h, ok := tools[p.Name]
	if !ok {
		return nil, &rpcError{-32602, "unknown tool: " + p.Name}
	}
	v, err := h(p.Arguments)
	if err != nil {
		log.Printf("tool %s: %v", p.Name, err)
		return failure(err), nil
	}
	if r, ok := v.(toolResult); ok {
		return r, nil
	}
	return result(v, false), nil
}

func decode(args json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// inside resolves p and checks that it is within one of the server's folders.
func (m *mcpServer) inside(p string) (string, error) {
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	r, err := resolvePath(p)
	if err != nil {
		return "", err
	}
	for _, f := range m.folders {
		if within(r, f) {
			return r, nil
		}
	}
	return "", fmt.Errorf("%s is outside the folders this server was started with (%s)", p, strings.Join(m.folders, ", "))
}

// covered reports whether an item lies within the server's folders: every path a tow
// or release touches, both as recorded and with symlinks resolved.
func (m *mcpServer) covered(it Item) bool {
	var paths []string
	switch it.Kind {
	case "temp":
		paths = []string{it.Path}
	case "branch":
		paths = []string{it.Repo}
	default: // worktree, ghost, junk
		paths = []string{it.Path, it.Repo}
		if it.Admin != "" {
			paths = append(paths, it.Admin)
		}
	}
	for _, p := range paths {
		if p == "" || !m.within(p) {
			return false
		}
	}
	return true
}

func (m *mcpServer) within(p string) bool {
	r, err := resolvePath(p)
	if err != nil {
		return false
	}
	in := func(x string) bool {
		for _, f := range m.folders {
			if within(x, f) {
				return true
			}
		}
		return false
	}
	return in(p) && in(r)
}

// scanItems scans roots and drops items outside the server's folders, such as temp
// folders found by the configured temp patterns elsewhere.
func (m *mcpServer) scanItems(s *Scanner, roots []string) []Item {
	var out []Item
	for _, it := range s.Scan(roots) {
		if m.covered(it) {
			out = append(out, it)
		}
	}
	return out
}

func (m *mcpServer) scan(args json.RawMessage) (any, error) {
	var a struct {
		Folders []string `json:"folders"`
		All     bool     `json:"all"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	roots := m.folders
	if len(a.Folders) > 0 {
		roots = nil
		for _, f := range a.Folders {
			r, err := m.inside(f)
			if err != nil {
				return nil, err
			}
			roots = append(roots, r)
		}
	}
	items := m.scanItems(newScanner(m.cfg), roots)
	list := []Item{}
	for _, it := range items {
		if a.All || it.Verdict != "keep" {
			list = append(list, it)
		}
	}
	return map[string]any{"folders": roots, "items": list, "totals": tally(items)}, nil
}

func (m *mcpServer) lot(args json.RawMessage) (any, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	es, err := Lot{m.cfg.Lot}.Entries()
	if err != nil {
		return nil, err
	}
	list := []Entry{}
	for _, e := range es {
		if m.covered(e.Item) {
			list = append(list, e)
		}
	}
	return map[string]any{"entries": list, "holding_days": m.cfg.Policy.LotDays}, nil
}

func (m *mcpServer) claim(args json.RawMessage) (any, error) {
	var a struct {
		Path, By, TTL string
		IfFree        bool `json:"if_free"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	p, err := m.inside(a.Path)
	if err != nil {
		return nil, err
	}
	ttl := defaultClaimTTL
	if a.TTL != "" {
		if ttl, err = time.ParseDuration(a.TTL); err != nil {
			return nil, err
		}
	}
	return claimPathIf(p, a.By, ttl, time.Now(), a.IfFree)
}

func (m *mcpServer) done(args json.RawMessage) (any, error) {
	var a struct {
		Path, By string
		IfOwner  bool `json:"if_owner"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	p, err := m.inside(a.Path)
	if err != nil {
		return nil, err
	}
	return markDoneIf(p, a.By, time.Now(), a.IfOwner)
}

type towOutcome struct {
	Item   string `json:"item"`
	Towed  bool   `json:"towed"`
	ID     string `json:"id,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	Reason string `json:"reason"`
}

func (m *mcpServer) tow(args json.RawMessage) (any, error) {
	var a struct {
		Paths    []string `json:"paths"`
		Branches []struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		} `json:"branches"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if len(a.Paths)+len(a.Branches) == 0 {
		return nil, errors.New("give paths or branches to tow, as returned by scan")
	}
	type want struct {
		label, kind, key, repo string
		err                    error
	}
	var wants []want
	for _, p := range a.Paths {
		r, err := m.inside(p)
		wants = append(wants, want{label: p, key: r, err: err})
	}
	for _, b := range a.Branches {
		r, err := m.inside(b.Repo)
		wants = append(wants, want{label: b.Repo + " branch " + b.Branch, kind: "branch", key: b.Branch, repo: r, err: err})
	}

	lot := Lot{m.cfg.Lot}
	unlock, err := lot.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	s := newScanner(m.cfg)
	items := m.scanItems(s, m.folders)
	var out []towOutcome
	refused := false
	for _, w := range wants {
		o := towOutcome{Item: w.label}
		var it *Item
		for i := range items {
			c := &items[i]
			if (w.kind == "branch") == (c.Kind == "branch") && c.Path == w.key && (w.kind != "branch" || c.Repo == w.repo) {
				it = c
				break
			}
		}
		switch {
		case w.err != nil:
			o.Reason = "refused: " + w.err.Error()
		case it == nil:
			o.Reason = "refused: not found by a scan of the server's folders"
		case it.Verdict == "review":
			o.Reason = "refused: needs review by a person (" + it.Reason + "); niceday will not tow it through MCP"
		case it.Verdict != "tow":
			o.Reason = "refused: verdict is " + it.Verdict + " (" + it.Reason + ")"
		default:
			e, err := lot.Tow(s, *it)
			if err != nil {
				o.Reason = "refused: " + err.Error()
			} else {
				o.Towed, o.ID, o.Bytes, o.Reason = true, e.ID, e.Item.Bytes, "towed; undo with release id "+e.ID
				log.Printf("towed %s as %s", label(e.Item), e.ID)
			}
		}
		refused = refused || !o.Towed
		out = append(out, o)
	}
	return result(map[string]any{"results": out}, refused), nil
}

func (m *mcpServer) release(args json.RawMessage) (any, error) {
	var a struct{ ID string }
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	lot := Lot{m.cfg.Lot}
	unlock, err := lot.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	es, err := lot.Entries()
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.ID == a.ID {
			if !m.covered(e.Item) {
				return nil, fmt.Errorf("%s came from outside the folders this server was started with", label(e.Item))
			}
			if _, err := lot.Release(a.ID); err != nil {
				return nil, err
			}
			log.Printf("released %s", label(e.Item))
			return map[string]any{"released": e.Item.Path, "id": e.ID, "kind": e.Item.Kind}, nil
		}
	}
	return nil, fmt.Errorf("no item %q in the lot", a.ID)
}
