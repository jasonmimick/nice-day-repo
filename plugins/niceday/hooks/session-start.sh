#!/bin/sh
# SessionStart hook: if Claude is working in a linked git worktree (not the main
# checkout), claim that worktree for 24 hours so niceday never tows it while the
# session runs. Claiming again on resume, clear or compact renews the claim.
#
# Never fails the session: always exits 0, prints nothing on stdout (SessionStart
# stdout becomes context for Claude), and does nothing if niceday is not installed.

main() {
  here=$(dirname "$0")
  # shellcheck source=../scripts/lib.sh
  . "${CLAUDE_PLUGIN_ROOT:-$here/..}/scripts/lib.sh" || return 0

  nd=$(find_niceday) || return 0
  input=$(read_stdin)

  # cwd follows Claude into a worktree; CLAUDE_PROJECT_DIR stays where it started.
  dir=$(json_string cwd "$input") || dir=
  [ -n "$dir" ] || dir=${CLAUDE_PROJECT_DIR:-$PWD}

  root=$(worktree_root "$dir") || return 0
  "$nd" claim "$root" --by claude-code --ttl 24h || return 0

  # Remember the path for SessionEnd, keyed by session.
  sid=$(json_string session_id "$input") || sid=
  sdir=$(state_dir)
  mkdir -p "$sdir" && printf '%s\n' "$root" >"$sdir/$(session_key "$sid")"
}

main "$@" >/dev/null 2>&1
exit 0
