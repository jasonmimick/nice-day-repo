# niceday for Herdr

A [Herdr](https://herdr.dev) plugin. Herdr is an agent multiplexer; this plugin
lets it hand cleanup to `niceday` instead of deleting worktrees itself.

## What it does

| Entry | Kind | Effect |
|---|---|---|
| `niceday.scan` | action, popup pane | `niceday scan` of the focused pane's folder. Read-only. |
| `niceday.tow` | action, popup pane | Shows the dry run, asks `y/N`, and only on `y` runs `niceday tow --yes`. |
| `worktree.created`, `worktree.opened` | event hooks | Claim the worktree for 24 hours, as `herdr`. |
| `workspace.closed` | event hook | Mark the worktree done, if `herdr` still holds the claim. |

## Install

Install `niceday` first (`~/.local/bin/niceday`; see the [main README](../../README.md)).
Then:

```sh
herdr plugin install jasonmimick/nice-day-repo/integrations/herdr
```

Or, from a clone, while developing:

```sh
herdr plugin link /path/to/nice-day-repo/integrations/herdr
herdr plugin action list --plugin niceday
herdr plugin action invoke niceday.scan
```

Bind keys in your Herdr config (`prefix+n` and `prefix+shift+n` are Herdr defaults,
so these use `alt`):

```toml
[[keys.command]]
key = "prefix+alt+n"
type = "plugin_action"
command = "niceday.scan"
description = "niceday scan"

[[keys.command]]
key = "prefix+alt+t"
type = "plugin_action"
command = "niceday.tow"
description = "niceday tow (asks first)"
```

Needs `sh`, `git`, and `jq` or `python3` (to read event JSON; with neither, the
event hooks do nothing). Logs: `herdr plugin log list --plugin niceday`. Set
`NICEDAY_HOOK_VERBOSE=1` in Herdr's environment to log why a hook skipped.

## What it never does

- Delete anything, or run `niceday crush`. A tow moves items to `~/.niceday/lot`;
  `niceday release <id>` puts one back.
- Tow without a typed `y` in the popup.
- Replace or mark done a claim made by a person or another tool.
- Claim anything but a linked git worktree (checked with git), so a main checkout
  or `$HOME` is never claimed.
- Trust the event JSON: a path in it is used only if it is absolute, is passed
  after `--` so it can never be read as an option, and is never run through a
  shell.

Herdr's own "Delete worktree checkout" runs `git worktree remove`, which deletes
the folder with no undo. Closing the workspace instead marks it done, and niceday
tows it later only if nothing would be lost.

## Files

- `herdr-plugin.toml`: manifest (actions, popup panes, event hooks)
- `bin/open.sh`: action command; finds the focused pane's folder and opens the popup
- `bin/herdr-event.sh`: event hook; reads the path from `HERDR_PLUGIN_EVENT_JSON`
- `bin/niceday-hook`: a copy of [`../hooks/niceday-hook`](../hooks/niceday-hook)
- `bin/lib.sh`: JSON helper (jq, else python3)

## Checked against the docs, and what is unverified

Written against the Herdr v0.9.5 docs (`docs/next/website/src/content/docs/` at tag
v0.9.5: plugins, socket-api, cli-reference, marketplace), so
`min_herdr_version = "0.9.5"`.

Verified in the docs: manifest fields and id rules; argv `command` arrays with no
shell; commands run in the plugin folder; `HERDR_BIN_PATH`, `HERDR_PANE_ID`,
`HERDR_PLUGIN_EVENT`, `HERDR_PLUGIN_EVENT_JSON` and `HERDR_PLUGIN_CONTEXT_JSON`;
`placement = "popup"` with `width`/`height`; `herdr plugin pane open ... --placement
--env`; `herdr pane get`; the event names `worktree.created`, `worktree.opened` and
`workspace.closed`; `[[keys.command]]` with `type = "plugin_action"`; install from
`owner/repo/subdir`.

Unverified (the docs do not show them):

- The field names inside the event's `worktree` and `workspace` records. The hook
  tries `data.worktree.path`, `checkout_path`, `worktree_path`, `cwd`, the same
  under `data.workspace.worktree`, then `data.workspace.cwd`. The `data` wrapper
  matches the official example plugins. Whatever it finds must be a linked git
  worktree, or nothing happens. If no name matches, the hooks do nothing.
- The shape of `herdr pane get` output. `open.sh` reads
  `result.pane.foreground_cwd`, then `result.pane.cwd`; without either, the popup
  scans the `roots` in `~/.niceday/config.json` (or `$HOME`).
- Not yet run inside a real Herdr. The scripts are tested with a stand-in `herdr`
  binary and sample event JSON (`integrations/test/run.sh`).

## Marketplace

The [Herdr marketplace](https://herdr.dev/plugins/) lists public GitHub repos with
the topic `herdr-plugin` that have a valid `herdr-plugin.toml` on the default
branch, at the root or in a subfolder. To list this plugin, add the
`herdr-plugin` topic to the repository once this folder is on `main`.
