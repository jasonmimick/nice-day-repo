#!/bin/sh
# SessionEnd hook: mark done the worktree that this session claimed, so niceday may
# tow it after 1 hour idle if it is clean. Every scan safety check still applies;
# done only shortens the idle time.
#
# Nothing is marked done if another Claude Code session still works in the same
# worktree, if someone else has claimed it since (niceday keeps one record per
# path, and done would replace theirs), or if the claims cannot be read.
#
# SessionEnd hooks share a 1.5 second budget. This script makes one niceday call
# (done --if-owner, which checks the owner and writes under niceday's claims lock)
# and a few git calls, always exits 0 and prints nothing.

main() {
  lib="${CLAUDE_PLUGIN_ROOT:-$(dirname "$0")/..}/scripts/lib.sh"
  [ -f "$lib" ] && [ -r "$lib" ] || return 0
  # shellcheck source=../scripts/lib.sh
  . "$lib" || return 0

  input=$(read_stdin)
  sid=$(json_string session_id "$input") || sid=
  key=$(session_key "$sid") || return 0
  mine="$(state_dir)/$key"

  # Only the path this session claimed; nothing claimed means nothing to do.
  [ -f "$mine" ] || return 0
  root=$(cat "$mine" 2>/dev/null)
  rm -f "$mine"
  [ -n "$root" ] || return 0

  nd=$(find_niceday) || return 0
  release_root "$nd" "$mine" "$root"
}

main "$@" >/dev/null 2>&1
exit 0
