#!/bin/sh
# Action command: open the scan or tow popup for the focused pane's folder.
# Usage: sh bin/open.sh scan|tow
#
# Herdr runs action commands with the plugin folder as the working directory, so
# the folder to scan comes from the focused pane: `herdr pane get` (its
# foreground_cwd, else its cwd), else the invocation context. The JSON field
# paths below follow the Herdr docs' naming but are not shown verbatim there
# (unverified); if none is found the popup scans the "roots" in
# ~/.niceday/config.json, or $HOME if there are none.

here=$(dirname -- "$0")
[ -r "$here/lib.sh" ] || exit 0
. "$here/lib.sh"

entry=${1:-scan}
case $entry in scan | tow) ;; *) exit 2 ;; esac

hb=$(herdr_bin)
dir=
if [ -n "${HERDR_PANE_ID:-}" ]; then
  out=$("$hb" pane get "$HERDR_PANE_ID" 2>/dev/null) &&
    dir=$(first_string "$out" result.pane.foreground_cwd result.pane.cwd \
      result.foreground_cwd result.cwd)
fi
if [ -z "$dir" ] && [ -n "${HERDR_PLUGIN_CONTEXT_JSON:-}" ]; then
  dir=$(first_string "$HERDR_PLUGIN_CONTEXT_JSON" worktree.path focused_pane_cwd \
    pane.cwd workspace.cwd cwd)
fi

set -- plugin pane open --plugin "${HERDR_PLUGIN_ID:-niceday}" --entrypoint "$entry" \
  --placement popup --width 90% --height 80%
# "-" tells niceday-hook to use the roots in ~/.niceday/config.json, since the
# pane itself starts in the plugin folder.
case $dir in /*) [ -d "$dir" ] || dir=- ;; *) dir=- ;; esac
set -- "$@" --env "NICEDAY_FOLDER=$dir"
exec "$hb" "$@"
