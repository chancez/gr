-- What gr has for each repository: its change, the change's diff, and its threads.
local cli = require("gr.cli")
local config = require("gr.config")

local M = {}

---@class gr.Repo
---@field root string
---@field change? table gr change show --json, nil when the branch has no change
---@field diff? table gr diff --json
---@field threads table[] gr threads --json
---@field commit_diffs table<string, table> gr diff --commit --json, by the commit asked for
---@field head? string the commit lines count in: the change's head, or with no change, HEAD
---@field pinned? string a change picked with :Gr change, in place of the current branch's
---@field loaded_at? number
---@field waiting? function[] callbacks of a load in flight
---@field again? function[] callbacks of a forced load asked for during one in flight, to run after it

---@type table<string, gr.Repo>
M.repos = {}

--- The repository root and the path in it of buffer buf, or nil for a buffer of no file in one.
---@return string?, string?
function M.locate(buf)
  if vim.bo[buf].buftype ~= "" then
    return nil
  end
  local name = vim.api.nvim_buf_get_name(buf)
  if name == "" then
    return nil
  end
  local root = vim.fs.root(name, ".git")
  if not root then
    return nil
  end
  root = vim.uv.fs_realpath(root) or root
  local dir = vim.uv.fs_realpath(vim.fs.dirname(name)) or vim.fs.dirname(name)
  local path = vim.fs.relpath(root, vim.fs.joinpath(dir, vim.fs.basename(name)))
  if not path then
    return nil
  end
  return root, path
end

function M.get(root)
  local r = M.repos[root]
  if not r then
    r = { root = root, threads = {}, commit_diffs = {} }
    M.repos[root] = r
  end
  return r
end

--- Errors that mean there is no change to show, rather than a failure.
local function no_change(err)
  return err:find("^no open change") or err:find("^HEAD is not on a branch") or err:find("has no commits")
end

--- The --change argument for the repository's change, or for the current branch, none.
function M.change_args(r)
  if r.change then
    return { "--change", tostring(r.change.seq) }
  end
  return {}
end

--- Loads the repository's change, diff, and threads, unless loaded within refresh_interval or
--- force is set, then calls cb(err, repo). Loads in flight are shared.
---@param root string
---@param opts? { force?: boolean }
---@param cb? fun(err?: string, r: gr.Repo)
function M.load(root, opts, cb)
  local r = M.get(root)
  cb = cb or function() end
  local fresh = r.loaded_at and (vim.uv.now() - r.loaded_at) < config.options.refresh_interval * 1000
  if fresh and not (opts and opts.force) and not r.waiting then
    return cb(nil, r)
  end
  if r.waiting then
    if opts and opts.force then
      -- The load in flight may have read before what this one is for, as a write just made: load
      -- again after it.
      r.again = r.again or {}
      table.insert(r.again, cb)
    else
      table.insert(r.waiting, cb)
    end
    return
  end
  r.waiting = { cb }
  local function done(err)
    local waiting = r.waiting or {}
    r.waiting = nil
    if not err then
      r.loaded_at = vim.uv.now()
      r.commit_diffs = {}
    end
    for _, w in ipairs(waiting) do
      w(err, r)
    end
    if not err then
      vim.api.nvim_exec_autocmds("User", { pattern = "GrLoaded", data = { root = root } })
    end
    local again = r.again
    r.again = nil
    if again then
      M.load(root, { force = true }, function(e, loaded)
        for _, w in ipairs(again) do
          w(e, loaded)
        end
      end)
    end
  end

  -- change show finds a change without creating one, and records a new revision if it moved.
  cli.gr(root, { "change", "show", r.pinned }, nil, function(err, change)
    if err then
      if no_change(err) and not r.pinned then
        r.change, r.diff, r.threads = nil, nil, {}
        -- A first comment makes a change for the branch at its head.
        return cli.git(root, { "rev-parse", "HEAD" }, function(e, sha)
          r.head = not e and vim.trim(sha) or nil
          done()
        end)
      end
      return done(err)
    end
    r.change = change
    local args = { "--change", tostring(change.seq), "--sync=false" }
    local pending, failed = 2, nil
    local function step(e)
      failed = failed or e
      pending = pending - 1
      if pending == 0 then
        done(failed)
      end
    end
    cli.gr(root, vim.list_extend({ "threads" }, args), nil, function(e, threads)
      if not e then
        r.threads = threads or {}
      end
      step(e)
    end)
    cli.gr(root, vim.list_extend({ "diff" }, args), nil, function(e, diff)
      if not e then
        r.diff = diff
        r.head = diff.to
      end
      step(e)
    end)
  end)
end

--- The diff of commit, a commit-ish of the change, calling cb(err, diff).
function M.commit_diff(r, commit, cb)
  if r.commit_diffs[commit] then
    return cb(nil, r.commit_diffs[commit])
  end
  if not r.change then
    return cb("no change to find commit " .. commit .. " in")
  end
  local args = { "diff", "--change", tostring(r.change.seq), "--commit", commit, "--sync=false" }
  require("gr.cli").gr(r.root, args, nil, function(err, diff)
    if not err then
      r.commit_diffs[commit] = diff
    end
    cb(err, diff)
  end)
end

--- The file at path in diff, by its new or old path.
function M.file_in(diff, path)
  for _, f in ipairs(diff and diff.files or {}) do
    if f.path == path or f.old_path == path then
      return f
    end
  end
end

--- Calls cb(err, r) with root's repository as loaded, at once, reloading it meanwhile when it is
--- old; only one never loaded waits for its load. For what opens a box or a list, so it opens at
--- once.
function M.current(root, cb)
  local r = M.get(root)
  if r.loaded_at then
    M.load(root)
    return cb(nil, r)
  end
  M.load(root, nil, cb)
end

--- The revision of the change numbered seq.
function M.revision(r, seq)
  for _, rev in ipairs(r.change and r.change.revisions or {}) do
    if rev.seq == seq then
      return rev
    end
  end
end

--- Whether lines first to last are in a hunk of the file on side ("new" or "old").
function M.in_hunks(f, side, first, last)
  for _, h in ipairs(f.hunks) do
    local start, count = h.new_start, h.new_lines
    if side == "old" then
      start, count = h.old_start, h.old_lines
    end
    if count > 0 and first <= start + count - 1 and last >= start then
      return true
    end
  end
  return false
end

--- Which threads to show, by name: in buffers, as the show option says, and in lists.
M.filters = {
  unresolved = function(t)
    return t.state ~= "resolved"
  end,
  open = function(t)
    return t.state == "open"
  end,
  addressed = function(t)
    return t.state == "addressed"
  end,
  resolved = function(t)
    return t.state == "resolved"
  end,
  all = function()
    return true
  end,
}

--- The filters' names, for completion and messages.
M.filter_names = { "unresolved", "open", "addressed", "resolved", "all" }

--- The filter named name, by default the show option's.
function M.filter(name)
  return M.filters[(name and name ~= "") and name or require("gr.config").options.show]
end

--- Calls cb with the name comments by the author carry: the configured author's, else git's
--- user.name, read once per repository.
function M.me(r, cb)
  if r.me ~= nil then
    return cb(r.me or nil)
  end
  local author = require("gr.config").options.author
  if author then
    r.me = vim.trim((author:gsub("%s*<.*$", "")))
    return cb(r.me)
  end
  require("gr.cli").git(r.root, { "config", "user.name" }, function(err, name)
    r.me = not err and vim.trim(name) or false
    cb(r.me or nil)
  end)
end

--- The thread with ref.
function M.thread(r, ref)
  for _, t in ipairs(r.threads) do
    if t.ref == ref then
      return t
    end
  end
end

return M
