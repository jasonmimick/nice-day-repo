#!/bin/sh
# SessionEnd hook: mark done the worktree that SessionStart claimed for this
# session, so niceday may tow it after 1 hour idle if it is clean. Every scan
# safety check still applies; done only shortens the idle time.
#
# If another Claude Code session still holds a claim on the same worktree, it is
# left claimed: niceday keeps one record per path, and done would replace that
# session's claim.
#
# SessionEnd hooks get about 1.5 seconds in total. This script makes one niceday
# call, always exits 0 and prints nothing.

main() {
  here=$(dirname "$0")
  # shellcheck source=../scripts/lib.sh
  . "${CLAUDE_PLUGIN_ROOT:-$here/..}/scripts/lib.sh" || return 0

  nd=$(find_niceday) || return 0
  input=$(read_stdin)
  sid=$(json_string session_id "$input") || sid=
  sdir=$(state_dir)
  mine="$sdir/$(session_key "$sid")"

  # Only the path this session claimed; nothing claimed means nothing to do.
  [ -f "$mine" ] || return 0
  root=$(head -n 1 "$mine")
  rm -f "$mine"
  [ -n "$root" ] || return 0

  # Drop records of sessions that ended without SessionEnd; their 24h claims have
  # lapsed by now anyway.
  find "$sdir" -type f -mmin +1440 -exec rm -f {} + 2>/dev/null

  # Another live session on the same worktree keeps it claimed. If the check
  # itself fails, do not mark done: a lost claim is worse than a late tow.
  others=$(find "$sdir" -type f -mmin -1440 2>/dev/null) || return 0
  busy=$(printf '%s\n' "$others" | while IFS= read -r f; do
    [ -n "$f" ] && [ "$f" != "$mine" ] &&
      [ "$(head -n 1 "$f" 2>/dev/null)" = "$root" ] && echo y
  done)
  [ -z "$busy" ] || return 0

  "$nd" done "$root" --by claude-code
}

main "$@" >/dev/null 2>&1
exit 0
