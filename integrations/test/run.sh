#!/bin/sh
# pass never fails, so "A && pass || fail" is safe here.
# shellcheck disable=SC2015
# Tests for integrations/: syntax checks, then the shell and Lua glue against a
# temporary git repo with HOME pointed at a temporary folder.
#
#   go build -o /tmp/niceday ./cmd/niceday
#   NICEDAY=/tmp/niceday sh integrations/test/run.sh
#
# SH=bash (default sh) runs the hook scripts under another shell.
#
# Needs git, python3 (3.11+ for tomllib). Uses shellcheck, jq and lua5.4/luac5.4
# when present and says which checks it skipped. Never touches real folders: the
# config written into the temporary HOME has no temp_globs, so the tow tests
# only see the fixture.

set -u
unset CDPATH
here=$(cd "$(dirname -- "$0")" && pwd -P)
ints=$(dirname -- "$here")
: "${NICEDAY:?set NICEDAY to a built niceday binary}"
NICEDAY=$(cd "$(dirname -- "$NICEDAY")" && pwd -P)/$(basename -- "$NICEDAY")
export NICEDAY
SH=$(command -v "${SH:-sh}") || { echo "no shell ${SH:-sh}"; exit 1; }

fails=0
pass() { printf 'ok   %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*"; fails=$((fails + 1)); }
skip() { printf 'skip %s\n' "$*"; }
check() { _name=$1; shift; if "$@" >/dev/null 2>&1; then pass "$_name"; else fail "$_name"; fi; }

LUA=$(command -v lua5.4 || command -v lua || true)
LUAC=$(command -v luac5.4 || command -v luac || true)

# --- syntax -----------------------------------------------------------------

for f in "$ints"/hooks/niceday-hook "$ints"/herdr/bin/*.sh "$ints"/herdr/bin/niceday-hook "$here"/run.sh; do
  check "sh -n ${f#"$ints"/}" sh -n "$f"
  if command -v shellcheck >/dev/null 2>&1; then
    check "shellcheck ${f#"$ints"/}" shellcheck -s sh -x -P "$(dirname -- "$f")" "$f"
  fi
done
command -v shellcheck >/dev/null 2>&1 || skip "shellcheck (not installed)"

check "herdr/bin/niceday-hook is a copy of hooks/niceday-hook" \
  cmp "$ints/hooks/niceday-hook" "$ints/herdr/bin/niceday-hook"

check "herdr-plugin.toml parses and has the required fields" python3 -I -c '
import sys, tomllib
m = tomllib.load(open(sys.argv[1], "rb"))
for k in ("id", "name", "version", "min_herdr_version"):
    assert isinstance(m.get(k), str) and m[k], k
import re
assert re.fullmatch(r"[A-Za-z0-9.:_-]+", m["id"])
for kind in ("actions", "panes"):
    ids = [x["id"] for x in m.get(kind, [])]
    assert len(ids) == len(set(ids))
    for i in ids:
        assert re.fullmatch(r"[A-Za-z0-9:_-]+", i), i
for x in m.get("actions", []) + m.get("panes", []) + m.get("events", []):
    assert isinstance(x["command"], list) and all(isinstance(a, str) for a in x["command"])
known = {"worktree.created", "worktree.opened", "worktree.removed", "workspace.closed"}
for e in m.get("events", []):
    assert e["on"] in known, e["on"]
for p in m.get("panes", []):
    assert p.get("placement", "overlay") in ("overlay", "popup", "split", "tab", "zoomed")
' "$ints/herdr/herdr-plugin.toml"

if [ -n "$LUAC" ]; then
  for f in "$ints"/rex/*.lua; do check "luac -p ${f#"$ints"/}" "$LUAC" -p "$f"; done
else
  skip "luac (not installed)"
fi

# --- fixture ----------------------------------------------------------------

T=$(mktemp -d "${TMPDIR:-/tmp}/niceday-int.XXXXXX")
T=$(cd "$T" && pwd -P)
trap 'rm -rf "$T"' EXIT
export HOME="$T/home"
mkdir -p "$HOME/.niceday" "$HOME/.local/bin" "$T/code"
cat >"$HOME/.niceday/config.json" <<EOF
{"temp_globs": [], "lot": "$HOME/.niceday/lot"}
EOF
cp "$ints/hooks/niceday-hook" "$HOME/.local/bin/niceday-hook"
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com
(
  cd "$T/code" && git init -q -b main repo && cd repo && git commit -q --allow-empty -m init &&
    git worktree add -q ../wt1 -b agent/one && git worktree add -q ../wt2 -b agent/two &&
    git worktree add -q ../wt3 -b agent/three && mkdir -p ../wt1/sub &&
    git worktree add -q "../-odd name" -b agent/odd
) || { echo "fixture setup failed"; exit 1; }
age() { find "$T/code" -exec touch -h -d '10 days ago' {} + 2>/dev/null; }
age

HOOK="$ints/hooks/niceday-hook"
# Every niceday call the hooks make goes through this wrapper, which logs its
# arguments, so the tests can check that crush is never run and --yes only after
# a typed y.
WRAP="$T/niceday-logged"
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s"\nexec "%s" "$@"\n' "$T/calls" "$NICEDAY" >"$WRAP"
chmod +x "$WRAP"
: >"$T/calls"
hook() { NICEDAY=$WRAP $SH "$HOOK" "$@"; }
state() { # state PATH -> "<by> <state>" or empty
  "$NICEDAY" claims --json | python3 -I -c '
import json, sys
for c in json.load(sys.stdin):
    if c["path"] == sys.argv[1]:
        print(c["by"], c["state"])
' "$1"
}
expect_state() { # name path want
  _got=$(state "$2")
  if [ "$_got" = "$3" ]; then pass "$1"; else fail "$1 (got '$_got', want '$3')"; fi
}

# --- niceday-hook claim / done ------------------------------------------------

hook claim "$T/code/wt1" --by herdr
expect_state "claim records the claim" "$T/code/wt1" "herdr claimed"

out=$(hook claim "$T/code/repo" --worktree --by herdr 2>&1; hook claim "$T/nope" --by herdr 2>&1; hook claim 2>&1)
[ -z "$out" ] && pass "claim prints nothing, even on bad input" || fail "claim printed: $out"

hook claim "$T/code/repo" --worktree --by tmux
hook claim "$HOME" --worktree --by tmux
expect_state "--worktree refuses a main checkout" "$T/code/repo" ""
expect_state "--worktree refuses a folder outside git" "$HOME" ""

hook claim "$HOME" --by tmux
hook claim / --by tmux
hook claim "$T/code/repo" --by tmux
hook claim "$T" --by tmux
expect_state "claim refuses \$HOME" "$HOME" ""
expect_state "claim refuses /" "/" ""
expect_state "claim refuses a main checkout" "$T/code/repo" ""
expect_state "claim refuses a folder above \$HOME" "$T" ""

out=$(
  hook claim "$T/code/wt1" --by 2>&1; echo "rc=$?"
  hook "done" "$T/code/wt1" --by x --ttl 2>&1; echo "rc=$?"
  hook claim -- 2>&1; echo "rc=$?"
  hook claim -- a b --by x 2>&1; echo "rc=$?"
  hook claim -x --by x 2>&1; echo "rc=$?"
)
[ "$out" = "$(printf 'rc=0\nrc=0\nrc=0\nrc=0\nrc=0')" ] && pass "claim/done with a missing value or bad args exit 0 silently" ||
  fail "bad args: $out"

(cd "$T/code" && hook claim -- "-odd name" --by tool) 2>/dev/null
expect_state "claim with -- before a path that is not last is refused" "$T/code/-odd name" ""
(cd "$T/code" && hook claim --by tool -- "-odd name")
expect_state "claim -- takes a path starting with - and with a space" "$T/code/-odd name" "tool claimed"
(cd "$T/code" && hook "done" --by tool -- "-odd name")
expect_state "done -- with an odd path, by the owner" "$T/code/-odd name" "tool done"

hook claim "$T/code/wt2/." --worktree --by rex
expect_state "--worktree claims the worktree root" "$T/code/wt2" "rex claimed"
hook claim "$T/code/wt1/sub" --worktree --by herdr
expect_state "--worktree from a subfolder renews the root" "$T/code/wt1" "herdr claimed"

"$NICEDAY" claim "$T/code/wt3" --by person --ttl 48h >/dev/null
hook claim "$T/code/wt3" --by herdr
expect_state "claim leaves another owner's claim alone" "$T/code/wt3" "person claimed"
hook "done" "$T/code/wt3" --by herdr
expect_state "done leaves another owner's claim alone" "$T/code/wt3" "person claimed"

hook "done" "$T/code/wt2" --by herdr
expect_state "done by a non-owner changes nothing" "$T/code/wt2" "rex claimed"
hook "done" "$T/code/wt2" --worktree --by rex
expect_state "done by the owner marks done" "$T/code/wt2" "rex done"
hook claim "$T/code/wt2" --by rex
expect_state "claim after done claims again" "$T/code/wt2" "rex claimed"
grep -q '^claim .* --if-free$' "$T/calls" && ! grep '^claim ' "$T/calls" | grep -qv -- '--if-free' &&
  pass "every hook claim uses --if-free" || fail "hook claim without --if-free: $(grep '^claim ' "$T/calls" | tr '\n' ';')"
grep -q '^done .* --if-owner$' "$T/calls" && ! grep '^done ' "$T/calls" | grep -qv -- '--if-owner' &&
  pass "every hook done uses --if-owner" || fail "hook done without --if-owner: $(grep '^done ' "$T/calls" | tr '\n' ';')"

# --- herdr event hook -----------------------------------------------------------

herdr_event() { # event json [PATH override]
  HERDR_PLUGIN_EVENT=$1 HERDR_PLUGIN_EVENT_JSON=$2 PATH=${3:-$PATH} \
    NICEDAY=$WRAP $SH "$ints/herdr/bin/herdr-event.sh"
}
"$NICEDAY" "done" "$T/code/wt1" --by herdr >/dev/null
"$NICEDAY" claim "$T/code/wt1" --by x --ttl 1s >/dev/null
sleep 1
out=$(herdr_event worktree.created "{\"event\":\"worktree.created\",\"data\":{\"worktree\":{\"path\":\"$T/code/wt1\"},\"workspace\":{\"workspace_id\":\"2\"}}}" 2>&1)
[ -z "$out" ] && pass "herdr event prints nothing" || fail "herdr event printed: $out"
expect_state "herdr worktree.created claims" "$T/code/wt1" "herdr claimed"
herdr_event workspace.closed "{\"event\":\"workspace.closed\",\"data\":{\"workspace\":{\"workspace_id\":\"9\",\"cwd\":\"$T/code/repo\"}}}"
expect_state "herdr workspace.closed of the main checkout changes nothing" "$T/code/wt1" "herdr claimed"
herdr_event workspace.closed "{\"event\":\"workspace.closed\",\"data\":{\"workspace\":{\"workspace_id\":\"2\",\"worktree\":{\"path\":\"$T/code/wt1\"}}}}"
expect_state "herdr workspace.closed marks done" "$T/code/wt1" "herdr done"
herdr_event workspace.closed "{\"data\":{\"workspace\":{\"worktree\":{\"path\":\"$T/code/wt3\"}}}}"
expect_state "herdr workspace.closed leaves another owner's claim" "$T/code/wt3" "person claimed"
herdr_event worktree.opened '{"data": not json'
pass "herdr event survives bad JSON"
"$NICEDAY" claim "$T/code/wt2" --by herdr >/dev/null
(cd "$T/code/wt2" && herdr_event workspace.closed '{"data":{"workspace":{"worktree":{"path":"."}}}}')
expect_state "herdr event ignores a relative path" "$T/code/wt2" "herdr claimed"
(cd "$T/code" && herdr_event worktree.created '{"data":{"worktree":{"path":"-odd name"}}}')
expect_state "herdr event ignores a path starting with -" "$T/code/-odd name" "tool done"
# shellcheck disable=SC2016 # the $(...) and `...` must reach the hook unexpanded
herdr_event worktree.created '{"data":{"worktree":{"path":"$(touch pwned)"}}}'
# shellcheck disable=SC2016
(cd "$T" && herdr_event worktree.created '{"data":{"worktree":{"path":"/`touch pwned`"}}}')
herdr_event worktree.created '{"data":{"worktree":{"path":"--by=evil"}}}'
herdr_event worktree.created "{\"data\":{\"worktree\":{\"path\":\"$HOME\"}}}"
[ ! -e "$T/pwned" ] && [ ! -e "$ints/herdr/bin/pwned" ] && [ ! -e pwned ] &&
  pass "herdr event path is never run as a command" || fail "herdr event path was run"
expect_state "herdr event never claims \$HOME" "$HOME" ""
grep -q evil "$T/calls" && fail "herdr event path was read as an option" || pass "herdr event path is never an option"

# Without jq: the python3 fallback.
nojq="$T/nojq"
mkdir -p "$nojq"
for t in sh git python3 dirname basename cat awk sed grep tr cut find mkdir mv rm sleep env date; do
  p=$(command -v "$t") && ln -sf "$p" "$nojq/$t"
done
herdr_event worktree.opened "{\"data\":{\"worktree\":{\"path\":\"$T/code/wt1\"}}}" "$nojq"
expect_state "herdr event without jq (python3 fallback) claims" "$T/code/wt1" "herdr claimed"

# open.sh with a fake herdr binary that records its arguments.
fake="$T/fake-herdr"
cat >"$fake" <<EOF
#!/bin/sh
case "\$1 \$2" in
  "pane get") printf '{"id":"cli","result":{"type":"pane","pane":{"pane_id":"w1:p1","cwd":"%s","foreground_cwd":"%s"}}}\n' "$T/code/repo" "$T/code/wt2" ;;
  *) printf '%s\n' "\$@" >"$T/fake-args" ;;
esac
EOF
chmod +x "$fake"
HERDR_BIN_PATH=$fake HERDR_PANE_ID=w1:p1 HERDR_PLUGIN_ID=niceday sh "$ints/herdr/bin/open.sh" tow
if grep -qx "NICEDAY_FOLDER=$T/code/wt2" "$T/fake-args" && grep -qx popup "$T/fake-args" &&
  grep -qx tow "$T/fake-args"; then
  pass "herdr open.sh opens the tow popup for the pane's foreground folder"
else
  fail "herdr open.sh args: $(tr '\n' ' ' <"$T/fake-args")"
fi
HERDR_BIN_PATH=$fake sh "$ints/herdr/bin/open.sh" scan
grep -qx "NICEDAY_FOLDER=-" "$T/fake-args" && pass "herdr open.sh without a pane falls back to config roots" ||
  fail "herdr open.sh fallback args: $(tr '\n' ' ' <"$T/fake-args")"

# --- niceday-hook scan / tow ------------------------------------------------------

rm -rf "$HOME/.niceday/claims"
age
export NICEDAY_HOOK_NO_PAUSE=1 NICEDAY_HOOK_TTY=/dev/stdin
out=$(hook scan "$T/code" </dev/null 2>&1)
case $out in *"$T/code/wt1"*"to tow"*) pass "scan shows the fixture" ;; *) fail "scan output: $out" ;; esac

out=$(echo n | hook tow "$T/code" 2>&1)
if [ -d "$T/code/wt1" ] && case $out in *"Nothing moved."*) true ;; *) false ;; esac; then
  pass "tow answered n moves nothing"
else
  fail "tow n: $out"
fi
out=$(hook tow "$T/code" </dev/null 2>&1)
[ -d "$T/code/wt1" ] && pass "tow with no answer moves nothing" || fail "tow with no answer moved: $out"
for a in "" "no" "yes please" "yy" "Yes" "n y"; do
  printf '%s\n' "$a" | hook tow "$T/code" >/dev/null 2>&1
done
[ -d "$T/code/wt1" ] && pass "tow moves nothing unless the answer is y, Y, yes or YES" || fail "tow moved on a fuzzy answer"
grep -q -- '--yes' "$T/calls" && fail "--yes passed before a typed y" || pass "no --yes before a typed y"

"$NICEDAY" claim "$T/code/wt3" --by person >/dev/null
out=$(echo y | hook tow "$T/code" 2>&1)
if [ ! -e "$T/code/wt1" ] && [ -d "$T/code/wt3" ] && "$NICEDAY" lot | grep -q wt1; then
  pass "tow answered y impounds idle worktrees and keeps the claimed one"
else
  fail "tow y: $out"
fi
[ "$(grep -c -- '--yes' "$T/calls")" -eq 1 ] && pass "exactly one tow --yes, after the typed y" ||
  fail "tow --yes calls: $(grep -- '--yes' "$T/calls" | tr '\n' ';')"
id=$("$NICEDAY" lot | awk '/wt1/ {print $1; exit}')
"$NICEDAY" release "$id" >/dev/null 2>&1 && [ -d "$T/code/wt1" ] &&
  pass "release puts a towed worktree back" || fail "release $id"

(cd "$T" && NICEDAY_FOLDER=- hook scan </dev/null >/dev/null 2>&1) && pass "scan with NICEDAY_FOLDER=- runs" ||
  fail "scan with NICEDAY_FOLDER=-"

# --- Rex Lua, with a stand-in for the rex API ---------------------------------------

if [ -n "$LUA" ]; then
  rm -rf "$HOME/.niceday/claims"
  "$NICEDAY" claim "$T/code/wt3" --by person >/dev/null
  cat >"$T/mock.lua" <<'EOF'
-- Minimal stand-in for the parts of the rex API the scripts use.
local function q(s) return "'" .. tostring(s):gsub("'", "'\\''") .. "'" end
local handlers, actions, binds, windows = {}, {}, {}, {}
local pwds = {}
rex = {
  on = function(ev, fn) handlers[ev] = fn end,
  action = function(t) assert(t.name and t.title and t.run); actions[t.name] = t end,
  bind = function(k, a) binds[k] = a end,
  log = function() end,
  exec = function(argv, opts)
    local parts = {}
    for i, a in ipairs(argv) do parts[i] = q(a) end
    local f = io.popen(table.concat(parts, " ") .. " 2>/dev/null")
    local out = f:read("a")
    local ok = f:close()
    return { ok = ok and true or false, code = ok and 0 or 1, stdout = out, stderr = "" }
  end,
  block = function(id, creator)
    assert(creator == "com.superlogical.terminal")
    if not pwds[id] then return nil, "no such block" end
    return { id = id, call = function(_, m) assert(m == "pwd"); return { pwd = pwds[id] } end }
  end,
  layout = { block = function(t) return t end },
  session = { new_window = function(t) windows[#windows + 1] = t; return {} end },
}
return { handlers = handlers, actions = actions, binds = binds, windows = windows, pwds = pwds }
EOF
  cat >"$T/rex-test.lua" <<'EOF'
local T, ints = arg[1], arg[2]
package.path = T .. "/?.lua;" .. package.path
local m = require("mock")
local function claim_of(path)
  local f = io.popen("'" .. os.getenv("NICEDAY") .. "' claims --json")
  local s = f:read("a"); f:close()
  for p, by, st in s:gmatch('"path": "([^"]*)",%s*"by": "([^"]*)",%s*"state": "([^"]*)"') do
    if p == path then return by .. " " .. st end
  end
  return ""
end
local function expect(name, got, want)
  print((got == want and "ok   " or "FAIL ") .. name .. (got == want and "" or (" (got '" .. got .. "', want '" .. want .. "')")))
end

dofile(ints .. "/rex/niceday-watch.lua")
local H = m.handlers
m.pwds["b1"] = "file://host" .. T .. "/code/wt1/sub"
m.pwds["b2"] = T .. "/code/wt1"
m.pwds["b3"] = "file://host" .. T .. "/home"
m.pwds["b4"] = T .. "/code/wt3"
H["terminal.program_status_changed"]({ block_id = "b1" }, { id = "x", record = { state = "idle" } })
expect("rex: idle does not claim", claim_of(T .. "/code/wt1"), "")
H["terminal.program_status_changed"]({ block_id = "b1" }, { id = "x", record = { state = "working" } })
expect("rex: working claims the worktree root", claim_of(T .. "/code/wt1"), "rex claimed")
H["terminal.program_status_changed"]({}, { block_id = "b2", record = { state = "working" } })
H["terminal.program_status_changed"]({ block_id = "b3" }, { record = { state = "working" } })
expect("rex: working outside a worktree claims nothing", claim_of(T .. "/home"), "")
H["terminal.program_status_changed"]({ block_id = "b4" }, { record = { state = "working" } })
expect("rex: another owner's claim is left alone", claim_of(T .. "/code/wt3"), "person claimed")
H["block_closed"]({}, { block_id = "b1", reason = "exit" })
expect("rex: closing one of two blocks keeps the claim", claim_of(T .. "/code/wt1"), "rex claimed")
H["block_closed"]({}, { block_id = "b2", reason = "exit" })
expect("rex: closing the last block marks done", claim_of(T .. "/code/wt1"), "rex done")
H["block_closed"]({}, { block_id = "b4", reason = "exit" })
expect("rex: closing a block on another owner's claim changes nothing", claim_of(T .. "/code/wt3"), "person claimed")
H["block_closed"]({}, { block_id = "unknown" })

dofile(ints .. "/rex/niceday.lua")
assert(m.actions.niceday_scan and m.actions.niceday_tow, "actions defined")
m.pwds["f"] = "file://host" .. T .. "/code/wt2"
m.actions.niceday_tow.run({ block_id = "f" }, {})
local w = m.windows[#m.windows]
local opts = w.layout.options
expect("rex: tow window runs niceday-hook tow", opts.command[#opts.command], "tow")
expect("rex: tow window gets the block's folder", opts.command[2], "NICEDAY_FOLDER=" .. T .. "/code/wt2")
expect("rex: tow window starts in the block's folder", opts.cwd, T .. "/code/wt2")
expect("rex: window flavor", w.layout.flavor, "com.superlogical.terminal.shell")
expect("rex: window command runs without a shell", opts.shell, "none")
m.actions.niceday_scan.run({}, {})
opts = m.windows[#m.windows].layout.options
expect("rex: scan without a block uses config roots", opts.command[2], "NICEDAY_FOLDER=-")
EOF
  out=$("$LUA" "$T/rex-test.lua" "$T" "$ints" 2>&1)
  printf '%s\n' "$out"
  n=$(printf '%s\n' "$out" | grep -c '^FAIL\|^lua')
  fails=$((fails + n))
  printf '%s\n' "$out" | grep -q '^ok' || fail "rex Lua tests did not run"
else
  skip "rex Lua tests (lua not installed)"
fi

grep -q crush "$T/calls" && fail "a hook ran niceday crush" || pass "no hook ever ran niceday crush"

echo
if [ "$fails" -eq 0 ]; then echo "all passed"; else echo "$fails failed"; exit 1; fi
