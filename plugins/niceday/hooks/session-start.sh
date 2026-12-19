#!/bin/sh
# SessionStart hook: if Claude is working in a linked git worktree (not the main
# checkout), claim that worktree for 24 hours so niceday never tows it while the
# session runs. Claiming again on resume, clear or compact renews the claim. A live
# claim by another owner (a person, another tool) is left as it is.
#
# Never fails the session: always exits 0, prints nothing on stdout (SessionStart
# stdout becomes context for Claude), and does nothing if niceday is not installed.

main() {
  lib="${CLAUDE_PLUGIN_ROOT:-$(dirname "$0")/..}/scripts/lib.sh"
  [ -f "$lib" ] && [ -r "$lib" ] || return 0
  # shellcheck source=../scripts/lib.sh
  . "$lib" || return 0

  nd=$(find_niceday) || return 0
  input=$(read_stdin)

  # cwd follows Claude into a worktree; CLAUDE_PROJECT_DIR stays where it started.
  dir=$(json_string cwd "$input") || dir=
  [ -n "$dir" ] || dir=${CLAUDE_PROJECT_DIR:-$PWD}
  root=$(worktree_root "$dir") || return 0

  sid=$(json_string session_id "$input") || sid=
  track_root "$nd" "$sid" "$root"
}

main "$@" >/dev/null 2>&1
exit 0
