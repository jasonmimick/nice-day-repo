#!/bin/sh
# Starts the niceday MCP server for one folder: the project Claude Code opened.
# Usage: mcp.sh <project dir>
# The plugin does not install niceday. If it is missing, this explains how on
# stderr (stdout is the MCP channel) and exits 1, so /mcp shows the server failed.

here=$(dirname "$0")
# shellcheck source=./lib.sh
. "${CLAUDE_PLUGIN_ROOT:-$here/..}/scripts/lib.sh" || exit 1

dir=${1:-${CLAUDE_PROJECT_DIR:-$PWD}}
# An unsubstituted placeholder means an old Claude Code; fall back to the env var.
case $dir in
  *'${'*) dir=${CLAUDE_PROJECT_DIR:-$PWD} ;;
esac

if ! nd=$(find_niceday); then
  echo "niceday is not installed. Install it with:" >&2
  echo "  curl -fsSL https://raw.githubusercontent.com/jasonmimick/nice-day-repo/main/install.sh | sh" >&2
  exit 1
fi
exec "$nd" mcp "$dir"
