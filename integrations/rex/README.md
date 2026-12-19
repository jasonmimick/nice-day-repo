# niceday for Rex

[Rex](https://www.superlogical.com/rex/docs/) (Superlogical) is a terminal with a
built-in multiplexer, configured in one `init.lua`. Rex has no plugin system or
marketplace in its docs, so this is two Lua files you copy.

## What it does

| File | Kind | Effect |
|---|---|---|
| `niceday.lua` | custom actions for `init.lua` | `niceday_scan` opens a window with `niceday scan` of the focused block's folder (read-only). `niceday_tow` shows the dry run and asks `y/N` before `niceday tow --yes`. Binds `shift+cmd+j` to scan. |
| `niceday-watch.lua` | event script | When a program reports `working` (Program Status Protocol), claims the linked git worktree that block is in, as `rex`. When the block closes, marks it done if no other block uses it and `rex` still holds the claim. |

## Install

Install `niceday` and `niceday-hook` in `~/.local/bin` (see
[../README.md](../README.md#install-niceday-hook)). Then:

```sh
cp integrations/rex/niceday.lua integrations/rex/niceday-watch.lua ~/.config/rex/
```

Add the contents of `niceday.lua` to `~/.config/rex/init.lua` (paste it, or load
it from there), then:

```sh
rex config reload
rex actions                 # should list niceday_scan and niceday_tow
rex do niceday_scan
```

For claims, start the watcher from a terminal you keep open:

```sh
rex do ~/.config/rex/niceday-watch.lua
```

The Rex docs say `rex.on` handlers only run in a script started with `rex do`; in
`init.lua` they are never called. Only programs that report their status through
Rex's Program Status Protocol are seen; which agents do so is up to them.

If `niceday-hook` is somewhere else, change `HOOK` at the top of both files.

Both files assume the Rex server runs on the same machine as the code: `rex.exec`
runs on the machine with the config file, and the paths come from the session's
terminals. Sessions on a remote Rex server are not supported yet.

## What it never does

- Delete anything, or run `niceday crush`. A tow moves items to `~/.niceday/lot`;
  `niceday release <id>` puts one back.
- Tow without a typed `y`.
- Replace or mark done a claim by a person or another tool.
- Claim anything but a linked git worktree, so a main checkout or `$HOME` is never
  claimed.

## Checked against the docs, and what is unverified

Written against these pages: customize/actions, automate/lua-events,
build/program-status, reference/lua and reference/events.

Verified in the docs: `rex.action{ name, title, run, description, category,
keywords }` and `run(ctx, args)` with `ctx.block_id`; `rex.bind(key, action)`;
`rex.exec(argv, { timeout })` returning a table with `ok` and `stdout`;
`rex.session.new_window{ layout = rex.layout.block{ flavor, options = { command,
shell, cwd } } }` with flavor `com.superlogical.terminal.shell`, where
`shell = "none"` starts `command` directly instead of through a shell; `rex.block(id,
"com.superlogical.terminal")` and `b:call("pwd")`; `rex.on(event, fn(ctx, ev))`
only in `rex do` scripts; `rex.log`; the events `terminal.program_status_changed`
(`id`, `record`, `reason`) and `block_closed` (`block_id`, `reason`); the status
values `idle`, `working`, `done`, `blocked`, `error`.

Unverified:

- What the terminal `pwd` method returns (the docs say "the working directory the
  terminal last reported"). The scripts accept a path, a `file://` URL, or a table
  with `pwd`, `path` or `cwd`.
- What `record` holds in `terminal.program_status_changed`. The watcher reads
  `record.state`, the protocol's key name.
- Which block a terminal event came from: the watcher reads `ev.block_id`, then
  `ctx.block_id`.
- Whether the window closes when the command exits (the docs only say
  `exit = { on_completion = false }` keeps it open). `niceday-hook` waits for
  Enter before it exits, so the output stays readable either way.
- Loading `niceday.lua` from `init.lua` with `dofile` or `require` (the docs do not
  say); pasting it in works.
- Not yet run inside a real Rex. The Lua is tested against a stand-in for the rex
  API in `integrations/test/run.sh`.
