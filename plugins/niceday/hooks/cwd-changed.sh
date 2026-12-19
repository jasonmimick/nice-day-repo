#!/bin/sh
# CwdChanged hook: when Claude moves into a linked git worktree, claim it for this
# session, as SessionStart does. If the session had claimed a different worktree,
# that one is marked done, but only under the same rules as SessionEnd: no other
# Claude Code session works in it and the claim record is still this plugin's.
#
# Moving to a main checkout or a folder outside git changes nothing: the session
# keeps its worktree claimed. Moving within the same worktree renews the claim at
# most once an hour, so a busy session's claim never lapses.
#
# CwdChanged cannot block the change of folder. This script always exits 0 and
# prints nothing (stdout would be read as hook output).

main() {
  lib="${CLAUDE_PLUGIN_ROOT:-$(dirname "$0")/..}/scripts/lib.sh"
  [ -f "$lib" ] && [ -r "$lib" ] || return 0
  # shellcheck source=../scripts/lib.sh
  . "$lib" || return 0

  nd=$(find_niceday) || return 0
  input=$(read_stdin)

  dir=$(json_string new_cwd "$input") || dir=
  [ -n "$dir" ] || dir=$(json_string cwd "$input") || dir=
  [ -n "$dir" ] || return 0
  root=$(worktree_root "$dir") || return 0

  sid=$(json_string session_id "$input") || sid=
  if key=$(session_key "$sid"); then
    mine="$(state_dir)/$key"
    # Same worktree, renewed within the last hour: nothing to do.
    if [ -f "$mine" ] && [ "$(cat "$mine" 2>/dev/null)" = "$root" ] &&
      [ -z "$(find "$mine" -mmin +60 2>/dev/null)" ]; then
      return 0
    fi
  fi
  track_root "$nd" "$sid" "$root"
}

main "$@" >/dev/null 2>&1
exit 0
