# Helpers for the Herdr plugin scripts. POSIX sh. Sourced, not run.

unset CDPATH

# shellcheck disable=SC2034 # used by the scripts that source this file
ND_BY=herdr

say() { [ -n "${NICEDAY_HOOK_VERBOSE:-}" ] && printf 'niceday herdr: %s\n' "$*" >&2; return 0; }

herdr_bin() { printf '%s\n' "${HERDR_BIN_PATH:-herdr}"; }

# first_string JSON PATH... prints the first non-empty string found at one of the
# dotted PATHs (such as data.worktree.path) in JSON. Uses jq, else python3; with
# neither it fails, and the caller changes nothing.
first_string() {
  _js=$1
  shift
  if command -v jq >/dev/null 2>&1; then
    for _p in "$@"; do
      _v=$(printf '%s' "$_js" | jq -r --arg p "$_p" \
        'try (getpath($p | split(".")) | strings) catch empty' 2>/dev/null) || continue
      [ -n "$_v" ] && { printf '%s\n' "$_v"; return 0; }
    done
    return 1
  fi
  command -v python3 >/dev/null 2>&1 || return 1
  printf '%s' "$_js" | python3 -I -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(1)
for p in sys.argv[1:]:
    v = d
    for k in p.split("."):
        v = v.get(k) if isinstance(v, dict) else None
    if isinstance(v, str) and v:
        print(v)
        sys.exit(0)
sys.exit(1)
' "$@"
}
