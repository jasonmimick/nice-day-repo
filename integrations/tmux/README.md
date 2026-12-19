# niceday for tmux

Two key bindings that open `niceday` in a popup over the current pane.

| Keys | Effect |
|---|---|
| `prefix` `N` | `niceday scan` of the current pane's folder. Read-only. |
| `prefix` `M-n` | Shows the dry run, asks `y/N`, and only on `y` runs `niceday tow --yes`. |

## Install

Needs tmux 3.3 or later (`display-popup -T`, the popup title, came in 3.3), and `niceday` and `niceday-hook` in
`~/.local/bin` (see [../README.md](../README.md#install-niceday-hook)). Add to
`~/.tmux.conf`:

```tmux
source-file /path/to/nice-day-repo/integrations/tmux/niceday.tmux.conf
```

then `tmux source-file ~/.tmux.conf`. Change the keys in the file if they clash
with yours.

The popup starts in `#{pane_current_path}`, so it scans the folder the pane is in.
To scan the `roots` in `~/.niceday/config.json` instead, replace `scan` with
`scan -` in the binding.

## Claims

tmux does not know when an agent starts or finishes, so these bindings make no
claims. If you start agents with a script, add `niceday-hook claim` and
`niceday-hook done` to it ([hooks](../hooks/)).

## What it never does

- Delete anything, or run `niceday crush`. A tow moves items to `~/.niceday/lot`;
  `niceday release <id>` puts one back.
- Tow without a typed `y`.

## Checked

`display-popup -E -w -h -d -T` checked against tmux 3.4's command list and tmux's
CHANGES (`-T` is from 3.3); the file
loads in tmux 3.4 and `list-keys` shows both bindings (not run with an attached
client).
