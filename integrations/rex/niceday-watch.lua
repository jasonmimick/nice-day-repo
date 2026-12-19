-- Nice Day Repo for Rex: claim worktrees while programs work in them.
--
-- Run with `rex do ~/.config/rex/niceday-watch.lua` from a terminal you keep
-- open; the Rex docs say `rex.on` handlers only run in a script started that
-- way, not in init.lua.
--
--   terminal.program_status_changed with state "working":
--       claim the linked git worktree the block is in, by "rex", for 24 hours
--       (renewed at most once an hour). Not a worktree (a main checkout, $HOME):
--       nothing happens. A claim by another owner is left alone.
--   block_closed:
--       mark done the worktrees this script claimed for that block, if no other
--       open block still uses them and "rex" still holds the claim.
--
-- Nothing is deleted. `done` only lets niceday tow the folder after 1 hour idle
-- if every safety check still passes, and a tow is reversible.
--
-- Unverified against the docs: the docs list the fields of
-- terminal.program_status_changed as `id`, `record` and `reason` without
-- describing `record`, so the state is read from record.state (the protocol's
-- key name). Which block an event came from is read from ev.block_id, then
-- ctx.block_id.

local HOOK = os.getenv("HOME") .. "/.local/bin/niceday-hook"
local BY = "rex"
local TERMINAL = "com.superlogical.terminal"
local RENEW_SECONDS = 3600

local block_paths = {} -- block id -> top folder of its checkout when claimed
local last_claim = {} -- path -> os.time() of the last claim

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

local function block_id(ctx, ev)
  return (ev and ev.block_id) or (ctx and ctx.block_id)
end

local function block_dir(id)
  local b = rex.block(id, TERMINAL)
  if not b then
    return nil
  end
  local ok, r = pcall(function() return b:call("pwd") end)
  if not ok then
    return nil
  end
  return path_from(r)
end

-- toplevel returns the top folder of dir's git checkout, or nil.
local function toplevel(dir)
  local res = rex.exec({ "git", "-C", dir, "rev-parse", "--show-toplevel" }, { timeout = 5 })
  if not res or not res.ok or type(res.stdout) ~= "string" then
    return nil
  end
  return path_from((res.stdout:gsub("%s+$", "")))
end

local function hook(verb, path)
  local res, err = rex.exec({ "sh", HOOK, verb, path, "--worktree", "--by", BY }, { timeout = 10 })
  if not res or not res.ok then
    rex.log("warn", "niceday-hook " .. verb .. " failed: " .. tostring(err or (res and res.code)))
  end
end

rex.on("terminal.program_status_changed", function(ctx, ev)
  local rec = ev and ev.record
  local state = type(rec) == "table" and rec.state or nil
  if state ~= "working" then
    return
  end
  local id = block_id(ctx, ev)
  if not id then
    return
  end
  local dir = block_dir(id)
  dir = dir and toplevel(dir)
  if not dir then
    return
  end
  block_paths[id] = dir
  local now = os.time()
  if last_claim[dir] and now - last_claim[dir] < RENEW_SECONDS then
    return
  end
  last_claim[dir] = now
  hook("claim", dir)
end)

rex.on("block_closed", function(ctx, ev)
  local id = block_id(ctx, ev)
  local dir = id and block_paths[id]
  if not dir then
    return
  end
  block_paths[id] = nil
  for _, other in pairs(block_paths) do
    if other == dir then
      return
    end
  end
  last_claim[dir] = nil
  hook("done", dir)
end)
