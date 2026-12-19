-- Nice Day Repo for Rex: custom actions for init.lua.
--
-- Paste this into ~/.config/rex/init.lua (or load it from there), set HOOK to
-- where niceday-hook is installed, then run `rex config reload`.
--
--   niceday_scan  opens a window with `niceday scan` for the focused block's
--                 folder (read-only)
--   niceday_tow   opens a window that shows the dry run and asks y/N before
--                 `niceday tow --yes`; towed items go to the reversible lot
--
-- Neither action deletes anything or runs `niceday crush`.
--
-- Written against https://www.superlogical.com/rex/docs/ (customize/actions,
-- reference/lua). Unverified: the exact value the terminal `pwd` method returns
-- (the docs say only "the working directory the terminal last reported"), so a
-- string, a file:// URL or a table with a `pwd` field are all accepted.

local HOOK = os.getenv("HOME") .. "/.local/bin/niceday-hook"
local TERMINAL = "com.superlogical.terminal"
local SHELL = "com.superlogical.terminal.shell"

-- path_from turns whatever the pwd method returned into an absolute path, or nil.
local function path_from(v)
  if type(v) == "table" then
    v = v.pwd or v.path or v.cwd
  end
  if type(v) ~= "string" then
    return nil
  end
  if v:sub(1, 7) == "file://" then
    v = v:gsub("^file://[^/]*", "")
    v = v:gsub("%%(%x%x)", function(h) return string.char(tonumber(h, 16)) end)
  end
  if v:sub(1, 1) ~= "/" or v:find("[%c]") then
    return nil
  end
  return v
end

-- block_dir returns the folder the focused terminal block last reported, or nil.
local function block_dir(ctx)
  if not ctx or not ctx.block_id then
    return nil
  end
  local b = rex.block(ctx.block_id, TERMINAL)
  if not b then
    return nil
  end
  local ok, r = pcall(function() return b:call("pwd") end)
  if not ok then
    return nil
  end
  return path_from(r)
end

local function open_hook(ctx, verb)
  local dir = block_dir(ctx)
  local env_folder = dir or "-" -- "-": the roots in ~/.niceday/config.json
  local _, err = rex.session.new_window{
    layout = rex.layout.block{
      flavor = SHELL,
      options = {
        command = { "env", "NICEDAY_FOLDER=" .. env_folder, "sh", HOOK, verb },
        -- "none" starts the command directly, not through a shell, so a folder
        -- name is never parsed as shell syntax.
        shell = "none",
        cwd = dir,
      },
    },
  }
  if err then
    error(err, 0)
  end
end

rex.action{
  name = "niceday_scan",
  title = "niceday: scan for leftovers",
  description = "Show abandoned worktrees, temp folders and scratch files (read-only)",
  category = "niceday",
  keywords = { "cleanup", "worktree", "niceday" },
  run = function(ctx) open_hook(ctx, "scan") end,
}

rex.action{
  name = "niceday_tow",
  title = "niceday: tow leftovers to the lot (asks first)",
  description = "Dry run, then y/N before moving items to the reversible impound lot",
  category = "niceday",
  keywords = { "cleanup", "worktree", "niceday", "tow" },
  run = function(ctx) open_hook(ctx, "tow") end,
}

-- Optional key bindings; change or remove.
rex.bind("shift+cmd+j", "niceday_scan")
