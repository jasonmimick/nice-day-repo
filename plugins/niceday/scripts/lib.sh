# Shared helpers for the niceday plugin's hook and MCP scripts. POSIX sh.
# Sourced, not run. Every function returns non-zero instead of exiting.
#
# Callers check that this file is readable before sourcing it: in dash, a failed
# `.` exits the whole script, even with `|| return`.

# A CDPATH entry could send the relative `cd` calls below somewhere else and make
# them print the folder on stdout.
unset CDPATH

# The claim owner name this plugin uses. Claims by any other name are never
# replaced or marked done by the hooks.
ND_BY=claude-code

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

# json_string KEY JSON prints the string value of the top-level KEY in JSON. Uses
# jq when present; otherwise a small sed parser that handles \" \\ and \/ and gives
# up on any other escape. KEY must be a plain constant (it goes into a regex).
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
# repo or a folder outside git. rev-parse does not touch the index. Paths with a
# control character (such as a newline) are refused, so every printed root is one
# line that the state files and comparisons below can hold exactly.
worktree_root() {
  _dir=$1
  case $_dir in /*) ;; *) return 1 ;; esac
  [ -d "$_dir" ] || return 1
  command -v git >/dev/null 2>&1 || return 1
  _top=$(GIT_OPTIONAL_LOCKS=0 git -C "$_dir" rev-parse --show-toplevel 2>/dev/null) || return 1
  case $_top in /*) ;; *) return 1 ;; esac
  case $_top in *[[:cntrl:]]*) return 1 ;; esac
  # A linked worktree's top folder holds a .git file, not a folder. This also
  # catches a path whose trailing newline $(...) stripped.
  [ -f "$_top/.git" ] || return 1
  _gd=$(GIT_OPTIONAL_LOCKS=0 git -C "$_top" rev-parse --git-dir 2>/dev/null) || return 1
  _cd=$(GIT_OPTIONAL_LOCKS=0 git -C "$_top" rev-parse --git-common-dir 2>/dev/null) || return 1
  # Both may be relative to $_top; resolve them to compare.
  _gd=$(cd "$_top" 2>/dev/null && cd -- "$_gd" 2>/dev/null && pwd -P) || return 1
  _cd=$(cd "$_top" 2>/dev/null && cd -- "$_cd" 2>/dev/null && pwd -P) || return 1
  [ "$_gd" != "$_cd" ] || return 1
  # A linked worktree's git dir is <common>/worktrees/<name>.
  case $_gd in
    "$_cd"/worktrees/*) ;;
    *) return 1 ;;
  esac
  _top=$(cd "$_top" 2>/dev/null && pwd -P) || return 1
  case $_top in *[[:cntrl:]]*) return 1 ;; esac
  printf '%s\n' "$_top"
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

# session_key prints a file-name-safe form of the session id: only letters,
# digits, _ and -, so an id such as "../x" or one with a newline can never name a
# file outside the state folder. Fails for an empty id.
session_key() {
  _k=$(printf '%s' "$1" | tr -c 'A-Za-z0-9_-' '_' | cut -c1-100)
  [ -n "$_k" ] || return 1
  printf '%s\n' "$_k"
}

# read_stdin prints the hook's JSON input, or nothing if stdin is a terminal.
read_stdin() {
  [ -t 0 ] && return 0
  cat 2>/dev/null
}

# claim_state ND PATH prints "<by><TAB><state>" for the live claim record on PATH,
# or nothing if there is none. It fails when the claims cannot be read or PATH
# cannot be matched reliably; callers then change nothing.
claim_state() {
  _out=$("$1" claims --json 2>/dev/null) || return 1
  if command -v jq >/dev/null 2>&1; then
    printf '%s' "$_out" |
      jq -r --arg p "$2" '.[] | select(.path == $p) | "\(.by)\t\(.state)"' 2>/dev/null
    return
  fi
  # Without jq, read niceday's indented JSON line by line. Only paths that JSON
  # writes unescaped can be matched; for any other, the answer is unknown.
  case $2 in *[[:cntrl:]\"\\\<\>\&]*) return 1 ;; esac
  printf '%s\n' "$_out" | awk -v p="$2" '
    function val(s) { sub(/^[ \t]*"[a-z]+": "/, "", s); sub(/",?[ \t]*$/, "", s); return s }
    /^[ \t]*"path": "/  { m = (val($0) == p); by = ""; next }
    m && /^[ \t]*"by": "/    { by = val($0); next }
    m && /^[ \t]*"state": "/ { print by "\t" val($0); m = 0 }
  '
}

# release_root ND MINE ROOT marks ROOT done, so niceday may tow it after 1 hour
# idle if every other check passes. It does so only if ROOT is still a linked
# worktree, no other session's state file names it (MINE, this session's own
# file, is skipped), and its claim record is still this plugin's live claim. A
# claim by anyone else, or claims that cannot be read, are left as they are.
release_root() {
  _rnd=$1
  _rmine=$2
  _r=$3
  case $_r in /*) ;; *) return 1 ;; esac
  [ "$(worktree_root "$_r")" = "$_r" ] || return 1
  _rsdir=$(state_dir)
  # Drop records of sessions that ended without SessionEnd; their 24h claims have
  # lapsed by now anyway.
  find "$_rsdir" -type f -mmin +1440 -exec rm -f {} + 2>/dev/null
  for _f in "$_rsdir"/*; do
    [ -f "$_f" ] || continue
    [ "$_f" = "$_rmine" ] && continue
    [ "$(cat "$_f" 2>/dev/null)" = "$_r" ] && return 0
  done
  _st=$(claim_state "$_rnd" "$_r") || return 1
  [ "$_st" = "$ND_BY	claimed" ] || return 0
  "$_rnd" done "$_r" --by "$ND_BY"
}

# track_root ND SID ROOT claims ROOT (a linked worktree) for 24 hours and records
# it as this session's worktree. A live claim by another owner is left alone, so
# a longer claim made by a person or another tool is never shortened. If the
# session had recorded a different worktree, that one is released (release_root).
# Without a session id the claim is made but not recorded, so nothing is ever
# marked done for it; it lapses after 24 hours.
track_root() {
  _tnd=$1
  _tsid=$2
  _troot=$3
  _tst=$(claim_state "$_tnd" "$_troot") || return 1
  case $_tst in
    "" | "$ND_BY	claimed" | *"	done") ;;
    *) return 0 ;;
  esac
  "$_tnd" claim "$_troot" --by "$ND_BY" --ttl 24h || return 1
  _tkey=$(session_key "$_tsid") || return 0
  _tsdir=$(state_dir)
  _tmine="$_tsdir/$_tkey"
  _told=
  [ -f "$_tmine" ] && _told=$(cat "$_tmine" 2>/dev/null)
  mkdir -p "$_tsdir" || return 1
  printf '%s\n' "$_troot" >"$_tmine.tmp.$$" && mv -f "$_tmine.tmp.$$" "$_tmine" || {
    rm -f "$_tmine.tmp.$$"
    return 1
  }
  if [ -n "$_told" ] && [ "$_told" != "$_troot" ]; then
    release_root "$_tnd" "$_tmine" "$_told"
  fi
  return 0
}
