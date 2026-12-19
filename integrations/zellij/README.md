# niceday for Zellij

Two key bindings that open `niceday` in a floating pane.

| Keys (normal mode) | Effect |
|---|---|
| `Alt y` | `niceday scan` (read-only) |
| `Alt u` | Shows the dry run, asks `y/N`, and only on `y` runs `niceday tow --yes` |

## Install

Needs `niceday` and `niceday-hook` in `~/.local/bin` (see
[../README.md](../README.md#install-niceday-hook)). Merge the `bind` blocks from
[`niceday.kdl`](niceday.kdl) into the `keybinds { normal { ... } }` section of
`~/.config/zellij/config.kdl`. Change the keys if they clash with yours.

## Folder

The pane scans the folder it starts in. Zellij usually starts new panes in the
focused pane's folder, but its docs do not say so for `Run`. If it scans the wrong
folder, add `cwd "/path/to/code"` inside the `Run { ... }` block, or change `scan`
to `scan -` to use the `roots` in `~/.niceday/config.json`.

## Claims

Zellij does not know when an agent starts or finishes, so these bindings make no
claims. If you start agents with a script, add `niceday-hook claim` and
`niceday-hook done` to it ([hooks](../hooks/)).

## What it never does

- Delete anything, or run `niceday crush`. A tow moves items to `~/.niceday/lot`;
  `niceday release <id>` puts one back.
- Tow without a typed `y`.

## Checked

The `Run` action and its `floating`, `close_on_exit`, `name`, `width`, `height`,
`x`, `y` and `cwd` options, and `bind "Alt n" { ... }` key syntax, are from the
Zellij docs (keybindings-possible-actions, keybindings-binding). The file parses
as KDL. Unverified: the default folder for `Run`, and whether `Alt y` and `Alt u`
are free in your setup. Not run in Zellij.
