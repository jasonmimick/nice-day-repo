# Shared helpers for the niceday plugin's hook and MCP scripts. POSIX sh.
# Sourced, not run. Every function returns non-zero instead of exiting.

# find_niceday prints the path of the niceday binary. install.sh puts it in
# ~/.local/bin (or $NICEDAY_BIN), which is often not on the PATH Claude Code got.
find_niceday() {
  if command -v niceday >/dev/null 2>&1; then
    command -v niceday
    return 0
  fi
  for _nd in "${NICEDAY_BIN:-}/niceday" "$HOME/.local/bin/niceday"; do
    if [ -x "$_nd" ] && [ -f "$_nd" ]; then
      printf '%s\n' "$_nd"
      return 0
    fi
  done
  return 1
}

# json_string KEY JSON prints the string value of the top-level KEY in JSON. Uses jq when present; otherwise a small sed parser that
# handles \" \\ and \/ and gives up on any other escape.
json_string() {
  _key=$1
  _json=$2
  if command -v jq >/dev/null 2>&1; then
    printf '%s' "$_json" | jq -r --arg k "$_key" '.[$k] // empty | strings' 2>/dev/null
    return 0
  fi
  # sed -E works with both GNU and BSD sed.
  _raw=$(printf '%s' "$_json" | tr '\n' ' ' |
    sed -E -n 's/.*"'"$_key"'"[[:space:]]*:[[:space:]]*"(([^"\\]|\\.)*)".*/\1/p')
  [ -n "$_raw" ] || return 1
  # Unescape \" \\ \/; any other escape (\n, \u00e9) fails rather than guessing.
  printf '%s' "$_raw" | awk '{
    out = ""; s = $0
    while ((i = index(s, "\\")) > 0) {
      c = substr(s, i + 1, 1)
      if (c != "\"" && c != "\\" && c != "/") exit 1
      out = out substr(s, 1, i - 1) c
      s = substr(s, i + 2)
    }
    printf "%s", out s
  }'
}

# worktree_root DIR prints the top folder of DIR's checkout if it is a linked
# worktree (git worktree add), and fails for a main checkout, a submodule, a bare
# repo or a folder outside git. rev-parse does not touch the index.
worktree_root() {
  _dir=$1
  [ -d "$_dir" ] || return 1
  command -v git >/dev/null 2>&1 || return 1
  _top=$(GIT_OPTIONAL_LOCKS=0 git -C "$_dir" rev-parse --show-toplevel 2>/dev/null) || return 1
  _gd=$(GIT_OPTIONAL_LOCKS=0 git -C "$_top" rev-parse --git-dir 2>/dev/null) || return 1
  _cd=$(GIT_OPTIONAL_LOCKS=0 git -C "$_top" rev-parse --git-common-dir 2>/dev/null) || return 1
  # Both may be relative to $_top; resolve them to compare.
  _gd=$(cd "$_top" 2>/dev/null && cd "$_gd" 2>/dev/null && pwd -P) || return 1
  _cd=$(cd "$_top" 2>/dev/null && cd "$_cd" 2>/dev/null && pwd -P) || return 1
  [ "$_gd" != "$_cd" ] || return 1
  # A linked worktree's git dir is <common>/worktrees/<name>.
  case $_gd in
    "$_cd"/worktrees/*) ;;
    *) return 1 ;;
  esac
  (cd "$_top" 2>/dev/null && pwd -P)
}

# state_dir prints the folder where the hooks remember which path each session
# claimed, so SessionEnd marks done the same path even if Claude changed folder.
state_dir() {
  if [ -n "${CLAUDE_PLUGIN_DATA:-}" ]; then
    printf '%s/sessions\n' "$CLAUDE_PLUGIN_DATA"
  else
    printf '%s/.niceday/claude-code-sessions\n' "$HOME"
  fi
}

# session_key prints a file-name-safe form of the session id.
session_key() {
  _k=$(printf '%s' "$1" | tr -c 'A-Za-z0-9_-' '_' | cut -c1-100)
  [ -n "$_k" ] || _k=no-session
  printf '%s\n' "$_k"
}

# read_stdin prints the hook's JSON input, or nothing if stdin is a terminal.
read_stdin() {
  [ -t 0 ] && return 0
  cat 2>/dev/null
}
