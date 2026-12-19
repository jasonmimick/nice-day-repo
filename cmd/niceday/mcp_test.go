package main

import (
	"bufio"
	"encoding/json"
	"io"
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
