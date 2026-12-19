package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mcpClient is a scripted MCP client talking to the server over in-memory pipes.
type mcpClient struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Reader
	next int
	done chan error
}

func startMCP(t *testing.T, cfg Config) *mcpClient {
	m, err := newMCP(cfg)
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &mcpClient{t: t, in: inW, out: bufio.NewReader(outR), done: make(chan error, 1)}
	go func() {
		err := m.serve(inR, outW)
		outW.Close()
		c.done <- err
	}()
	t.Cleanup(func() {
		inW.Close()
		if err := <-c.done; err != nil {
			t.Error(err)
		}
	})
	return c
}

func (c *mcpClient) send(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

// request sends a request and returns the reply's result, failing on a protocol error.
func (c *mcpClient) request(method string, params any) map[string]any {
	c.t.Helper()
	r := c.raw(method, params)
	if r["error"] != nil {
		c.t.Fatalf("%s: %v", method, r["error"])
	}
	return r["result"].(map[string]any)
}

func (c *mcpClient) raw(method string, params any) map[string]any {
	c.t.Helper()
	c.next++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	line, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(line, &r); err != nil {
		c.t.Fatalf("stdout carried something that is not JSON-RPC: %q", line)
	}
	if r["jsonrpc"] != "2.0" || r["id"] != float64(c.next) {
		c.t.Fatalf("bad reply: %s", line)
	}
	return r
}

// tool calls a tool and returns its structured result and whether it is an error.
func (c *mcpClient) tool(name string, args any) (map[string]any, bool, string) {
	c.t.Helper()
	r := c.request("tools/call", map[string]any{"name": name, "arguments": args})
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	sc, _ := r["structuredContent"].(map[string]any)
	return sc, r["isError"] == true, text
}

func TestMCPServer(t *testing.T) {
	f := setupRepo(t)
	towable, dirty := f.worktree("towable"), f.worktree("dirty")
	write(t, dirty+"/notes.txt", "unsaved work")
	f.age()
	f.cfg.Roots = []string{f.root}
	c := startMCP(t, f.cfg)

	init := c.request("initialize", map[string]any{"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}})
	if init["protocolVersion"] != "2025-06-18" || init["capabilities"].(map[string]any)["tools"] == nil {
		t.Fatalf("initialize: %v", init)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	c.request("ping", nil)
	if r := c.raw("no/such/method", nil); r["error"] == nil {
		t.Fatal("unknown method accepted")
	}

	tools := map[string]map[string]any{}
	for _, x := range c.request("tools/list", nil)["tools"].([]any) {
		tl := x.(map[string]any)
		tools[tl["name"].(string)] = tl
		if tl["inputSchema"].(map[string]any)["type"] != "object" {
			t.Fatalf("%s has no object input schema", tl["name"])
		}
	}
	for _, n := range []string{"scan", "lot", "claim", "done", "tow", "release"} {
		if tools[n] == nil {
			t.Fatalf("no %s tool", n)
		}
	}
	if len(tools) != 6 || tools["crush"] != nil {
		t.Fatalf("unexpected tools: %v", tools)
	}
	ann := func(n, k string) any { return tools[n]["annotations"].(map[string]any)[k] }
	if ann("scan", "readOnlyHint") != true || ann("lot", "readOnlyHint") != true || ann("tow", "destructiveHint") != true || ann("tow", "readOnlyHint") != false {
		t.Fatal("wrong annotations")
	}

	scan, isErr, _ := c.tool("scan", map[string]any{})
	verdicts := map[string]string{}
	for _, x := range scan["items"].([]any) {
		it := x.(map[string]any)
		verdicts[it["path"].(string)] = it["verdict"].(string)
	}
	if isErr || verdicts[towable] != "tow" || verdicts[dirty] != "review" {
		t.Fatalf("scan: %v", verdicts)
	}
	if _, isErr, _ := c.tool("scan", map[string]any{"folders": []string{"/etc"}}); !isErr {
		t.Fatal("scanned outside the folders")
	}

	// A review item is refused, and stays where it is.
	res, isErr, text := c.tool("tow", map[string]any{"paths": []string{dirty}})
	if !isErr || res["results"].([]any)[0].(map[string]any)["towed"] != false || !strings.Contains(text, "review") || !exists(dirty+"/notes.txt") {
		t.Fatalf("towed a review item: %s", text)
	}
	// A path outside the folders is refused.
	outside := t.TempDir()
	_, isErr, text = c.tool("tow", map[string]any{"paths": []string{outside}})
	if !isErr || !strings.Contains(text, "outside") || !exists(outside) {
		t.Fatalf("towed outside the folders: %s", text)
	}
	if _, isErr, text = c.tool("claim", map[string]any{"path": outside, "by": "a"}); !isErr || !strings.Contains(text, "outside") {
		t.Fatalf("claimed outside the folders: %s", text)
	}
	// Relative paths could escape through the server's working directory.
	if _, isErr, _ = c.tool("tow", map[string]any{"paths": []string{"../x"}}); !isErr {
		t.Fatal("accepted a relative path")
	}
	if r := c.raw("tools/call", map[string]any{"name": "crush", "arguments": map[string]any{}}); r["error"] == nil {
		t.Fatal("crush accepted")
	}

	// A claim through MCP keeps the towable worktree; done lets it go again.
	if _, isErr, text = c.tool("claim", map[string]any{"path": towable, "by": "agent-1", "ttl": "2h"}); isErr {
		t.Fatal(text)
	}
	if _, isErr, _ = c.tool("tow", map[string]any{"paths": []string{towable}}); !isErr || !exists(towable) {
		t.Fatal("towed a claimed worktree")
	}
	// Conditional claim and done never take over or close another owner's claim.
	if _, isErr, text = c.tool("claim", map[string]any{"path": towable, "by": "agent-2", "if_free": true}); !isErr || !strings.Contains(text, "held by agent-1") {
		t.Fatalf("if_free claim took over agent-1's claim: %s", text)
	}
	if _, isErr, text = c.tool("claim", map[string]any{"path": towable, "by": "agent-1", "ttl": "2h", "if_free": true}); isErr {
		t.Fatalf("if_free renewal by the owner refused: %s", text)
	}
	if _, isErr, text = c.tool("done", map[string]any{"path": towable, "by": "agent-2", "if_owner": true}); !isErr || !strings.Contains(text, "held by agent-1") {
		t.Fatalf("if_owner done by another owner accepted: %s", text)
	}
	if _, isErr, _ = c.tool("done", map[string]any{"path": towable, "if_owner": true}); !isErr {
		t.Fatal("if_owner done without by accepted")
	}
	if cs, _ := loadClaims(); len(cs) != 1 || cs[0].By != "agent-1" || cs[0].State != "claimed" {
		t.Fatalf("conditional calls changed the claim: %+v", cs)
	}
	if _, isErr, text = c.tool("done", map[string]any{"path": towable, "by": "agent-1", "if_owner": true}); isErr {
		t.Fatal(text)
	}
	if _, isErr, text = c.tool("done", map[string]any{"path": towable}); isErr {
		t.Fatal(text)
	}

	// The towable worktree is towed, then release puts it back.
	res, isErr, text = c.tool("tow", map[string]any{"paths": []string{towable}})
	r0 := res["results"].([]any)[0].(map[string]any)
	if isErr || r0["towed"] != true || exists(towable) {
		t.Fatalf("tow failed: %s", text)
	}
	lot, _, _ := c.tool("lot", map[string]any{})
	if n := len(lot["entries"].([]any)); n != 1 {
		t.Fatalf("lot has %d entries", n)
	}
	if _, isErr, text = c.tool("release", map[string]any{"id": r0["id"]}); isErr {
		t.Fatal(text)
	}
	if !exists(towable) || sh(t, towable, "git", "branch", "--show-current") != "agent/towable" {
		t.Fatal("release did not restore the worktree")
	}
	if _, isErr, _ = c.tool("release", map[string]any{"id": r0["id"]}); !isErr {
		t.Fatal("released twice")
	}
}

func TestMCPRejectsGarbage(t *testing.T) {
	f := setupRepo(t)
	c := startMCP(t, f.cfg)
	if _, err := c.in.Write([]byte("{not json\n")); err != nil {
		t.Fatal(err)
	}
	line, _ := c.out.ReadBytes('\n')
	var r map[string]any
	if json.Unmarshal(line, &r) != nil || r["error"].(map[string]any)["code"] != float64(-32700) {
		t.Fatalf("%s", line)
	}
	// The server keeps going after a bad line.
	c.request("ping", nil)
}

// rawLine sends one line as is and returns the decoded reply.
func (c *mcpClient) rawLine(line string) map[string]any {
	c.t.Helper()
	if _, err := c.in.Write([]byte(line + "\n")); err != nil {
		c.t.Fatal(err)
	}
	b, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(b, &r); err != nil {
		c.t.Fatalf("not JSON-RPC: %q", b)
	}
	return r
}

func code(r map[string]any) float64 {
	e, _ := r["error"].(map[string]any)
	n, _ := e["code"].(float64)
	return n
}

func TestMCPProtocolErrors(t *testing.T) {
	f := setupRepo(t)
	f.cfg.Roots = []string{f.root}
	c := startMCP(t, f.cfg)

	// Ids come back exactly as sent, strings included.
	if r := c.rawLine(`{"jsonrpc":"2.0","id":"abc-1","method":"ping"}`); r["id"] != "abc-1" || r["error"] != nil {
		t.Fatalf("string id: %v", r)
	}
	if r := c.rawLine(`{"jsonrpc":"2.0","id":0,"method":"ping"}`); r["id"] != float64(0) {
		t.Fatalf("zero id: %v", r)
	}
	// An unknown version gets the newest one; the shape is what clients expect.
	init := c.rawLine(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)["result"].(map[string]any)
	if init["protocolVersion"] != mcpVersions[0] || init["serverInfo"].(map[string]any)["name"] != "niceday" {
		t.Fatalf("initialize: %v", init)
	}
	// Notifications and responses get no reply: the next line answers the ping.
	c.in.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"))
	c.in.Write([]byte(`{"jsonrpc":"2.0","method":"no/such/notification"}` + "\n"))
	c.in.Write([]byte(`{"jsonrpc":"2.0","id":99,"result":{}}` + "\n"))
	if r := c.rawLine(`{"jsonrpc":"2.0","id":7,"method":"ping"}`); r["id"] != float64(7) {
		t.Fatalf("a notification or response was answered: %v", r)
	}
	for _, tc := range []struct {
		line string
		want float64
	}{
		{`{"jsonrpc":"2.0","id":2,"method":"no/such/method"}`, -32601},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call"}`, -32602},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"crush","arguments":{}}}`, -32602},
		{`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":"x"}`, -32602},
		{`{"jsonrpc":"2.0","id":6,"method":"initialize","params":[1]}`, -32602},
		{`{"jsonrpc":"1.0","id":8,"method":"ping"}`, -32600},
		{`{"jsonrpc":"2.0","id":9}`, -32600},
		{`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`, -32600},
		{`[{"jsonrpc":"2.0","id":10,"method":"ping"}]`, -32600},
		{`{"jsonrpc":"2.0","id":11,`, -32700},
	} {
		if r := c.rawLine(tc.line); code(r) != tc.want || r["result"] != nil {
			t.Errorf("%s: got %v, want code %v", tc.line, r, tc.want)
		}
	}
	// Bad tool arguments are a tool error the model can read, not a protocol error.
	_, isErr, text := c.tool("claim", map[string]any{"path": f.root, "by": "a", "bogus": 1})
	if !isErr || !strings.Contains(text, "invalid arguments") {
		t.Fatalf("bad arguments: %s", text)
	}
}

func TestMCPConfinement(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	it := f.expect("worktree", p, "tow")

	// The server's folder is <root>/w: a string prefix of <root>/wt, but not its parent.
	folder := filepath.Join(f.root, "w")
	outside := filepath.Join(f.root, "outside")
	os.MkdirAll(folder, 0o755)
	os.MkdirAll(outside, 0o755)
	if err := os.Symlink(outside, filepath.Join(folder, "escape")); err != nil {
		t.Fatal(err)
	}
	cfg := f.cfg
	cfg.Roots = []string{folder}
	c := startMCP(t, cfg)

	refused := func(tool string, args map[string]any) {
		t.Helper()
		if _, isErr, text := c.tool(tool, args); !isErr || strings.Contains(text, `"towed": true`) {
			t.Fatalf("%s %v was not refused: %s", tool, args, text)
		}
	}
	for _, path := range []string{
		p,                                      // prefix bug: /r/w vs /r/wt/a
		filepath.Join(folder, "..", "wt", "a"), // .. out of the folder
		filepath.Join(folder, "escape"),        // symlink out of the folder
		filepath.Join(folder, "escape", "new"), // through a symlink to a path not made yet
		"wt/a",                                 // relative
	} {
		refused("tow", map[string]any{"paths": []string{path}})
		refused("claim", map[string]any{"path": path, "by": "agent"})
		refused("done", map[string]any{"path": path})
		refused("scan", map[string]any{"folders": []string{path}})
	}
	refused("tow", map[string]any{"branches": []map[string]string{{"repo": f.repo, "branch": "agent/a"}}})
	if !exists(p) {
		t.Fatal("moved an item outside the folders")
	}
	if cs, _ := loadClaims(); len(cs) != 0 {
		t.Fatalf("recorded claims outside the folders: %+v", cs)
	}

	// An entry the CLI towed from outside the folders is not listed and not released.
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(f.scanner(), it)
	if err != nil {
		t.Fatal(err)
	}
	if l, _, _ := c.tool("lot", map[string]any{}); len(l["entries"].([]any)) != 0 {
		t.Fatalf("listed an entry from outside the folders: %v", l)
	}
	refused("release", map[string]any{"id": e.ID})
	if exists(p) {
		t.Fatal("released an entry from outside the folders")
	}
}
