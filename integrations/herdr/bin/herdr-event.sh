#!/bin/sh
# Event hook for worktree.created, worktree.opened and workspace.closed.
#
#   worktree.created / worktree.opened: claim the worktree for 24 hours, by
#     "herdr". Opening it again renews the claim.
#   workspace.closed: mark it done, only if "herdr" holds the live claim.
#
# The path comes from HERDR_PLUGIN_EVENT_JSON. The docs say worktree.created
# carries `worktree` and `workspace` records and workspace.closed a final
# `workspace` snapshot with optional `worktree` provenance, but they do not list
# the records' field names, so several likely names are tried (unverified).
# Whatever is found must be in a linked git worktree (niceday-hook --worktree
# checks with git), or nothing happens. Exits 0 and prints nothing (NICEDAY_HOOK_VERBOSE=1 to debug).

here=$(dirname -- "$0")
[ -r "$here/lib.sh" ] || exit 0
. "$here/lib.sh"

ev=${HERDR_PLUGIN_EVENT:-}
js=${HERDR_PLUGIN_EVENT_JSON:-}
[ -n "$js" ] || { say "no event JSON"; exit 0; }
[ -n "$ev" ] || ev=$(first_string "$js" event type name) || true

paths="data.worktree.path data.worktree.checkout_path data.worktree.worktree_path
data.worktree.cwd data.workspace.worktree.path data.workspace.worktree.checkout_path
data.workspace.worktree.worktree_path data.workspace.cwd"

# shellcheck disable=SC2086 # word splitting of the path list is intended
raw=$(first_string "$js" $paths) || { say "$ev: no path in event"; exit 0; }
# Event JSON is untrusted input: only an absolute path is used (a relative one
# would resolve against the plugin folder), and "--" keeps it from being read
# as an option.
case $raw in /*) ;; *) say "$ev: not an absolute path: $raw"; exit 0 ;; esac

case $ev in
  worktree.created | worktree.opened)
    exec sh "$here/niceday-hook" claim --worktree --by "$ND_BY" --ttl 24h -- "$raw"
    ;;
  workspace.closed)
    exec sh "$here/niceday-hook" "done" --worktree --by "$ND_BY" -- "$raw"
    ;;
  *)
    say "ignoring event: $ev"
    ;;
esac
exit 0
