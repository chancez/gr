-- :Gr diff: the change's whole diff, or one of its commits, in a tab of its own, through codediff.nvim
-- or Neovim's diff mode. The change's whole diff has the file in the worktree on its new side, so
-- LSP and the like work there; a commit's has both sides as committed.
local cli = require("gr.cli")
local config = require("gr.config")
local repo = require("gr.repo")
local where = require("gr.where")

local M = {}

local function report(err)
  if err then
    vim.notify("gr: " .. err, vim.log.levels.ERROR)
  end
end

local function has_codediff()
  return pcall(require, "codediff") and vim.fn.exists(":CodeDiff") == 2
end

--- The backend views open in: gr.diff.codediff or gr.diff.native.
function M.backend()
  local name = config.options.diff.backend
  if name == "auto" then
    name = has_codediff() and "codediff" or "native"
  end
  return require("gr.diff." .. name)
end

--- Loads root's change, starting one for the current branch if it has none, as gr review does.
local function ensure_change(root, cb)
  repo.load(root, { force = true }, function(err, r)
    if err or r.change then
      return cb(err, r)
    end
    cli.gr(root, { "review" }, nil, function(e)
      if e then
        return cb(e)
      end
      repo.load(root, { force = true }, cb)
    end)
  end)
end

--- Files a view shows: the commit message is not one.
local function viewable(files)
  return vim.tbl_filter(function(f)
    return f.path ~= "/COMMIT_MSG"
  end, files)
end

--- Opens the change's whole diff, or with commit, a commit-ish of the change, the commit's. Calls
--- cb(err) once the view is opening.
---@param commit? string
---@param cb? fun(err?: string)
function M.open(commit, cb)
  cb = cb or report
  local root = where.root()
  if not root then
    return cb("not in a git repository")
  end
  ensure_change(root, function(err, r)
    if err then
      return cb(err)
    end
    if not commit then
      local files = viewable(r.diff.files)
      if #files == 0 then
        return cb("change #" .. r.change.seq .. " changes nothing")
      end
      return M.backend().open({ root = root, from = r.diff.from, files = files }, cb)
    end
    repo.commit_diff(r, commit, function(e, d)
      if e then
        return cb(e)
      end
      if d.from == "" then
        return cb("commit " .. d.commit:sub(1, 8) .. " has no parent to diff against")
      end
      local files = viewable(d.files)
      if #files == 0 then
        return cb("commit " .. d.commit:sub(1, 8) .. " changes no files")
      end
      M.backend().open({ root = root, from = d.from, to = d.to, commit = d.commit, files = files }, cb)
    end)
  end)
end

--- Picks one of the change's commits to open.
function M.commits()
  local root = where.root()
  if not root then
    return report("not in a git repository")
  end
  ensure_change(root, function(err, r)
    if err then
      return report(err)
    end
    local commits = r.change.reviewed.commits
    if #commits == 0 then
      return report("change #" .. r.change.seq .. " has no commits")
    end
    vim.ui.select(commits, {
      prompt = "Commit of change #" .. r.change.seq,
      format_item = function(c)
        return (c.reviewed and "[x] " or "[ ] ") .. c.sha:sub(1, 8) .. " " .. c.subject
      end,
    }, function(c)
      if c then
        M.open(c.sha)
      end
    end)
  end)
end

--- The keys of a view: { mode, lhs, fn, desc } for each one configured.
---@param s gr.Session
---@param backend table the view's backend, for next_file
function M.keymaps(s, backend)
  local gr = require("gr")
  local keys = config.options.diff.keys
  local function line()
    return vim.api.nvim_win_get_cursor(0)[1]
  end
  local out = {}
  local function add(name, mode, fn, desc)
    if keys[name] then
      table.insert(out, { mode = mode, lhs = keys[name], fn = fn, desc = "gr: " .. desc })
    end
  end
  add("comment", "n", function()
    gr.comment(line(), line())
  end, "comment on the line")
  add("comment", "x", function()
    local first, last = vim.fn.line("v"), vim.fn.line(".")
    vim.api.nvim_feedkeys(vim.keycode("<Esc>"), "nx", false)
    gr.comment(math.min(first, last), math.max(first, last))
  end, "comment on the lines")
  add("comment_file", "n", gr.comment_file, "comment on the file")
  add("thread", "n", function()
    gr.thread()
  end, "show the thread here")
  add("next_thread", "n", function()
    gr.jump(1)
  end, "next thread")
  add("prev_thread", "n", function()
    gr.jump(-1)
  end, "previous thread")
  add("mark_next", "n", function()
    gr.mark(true, vim.api.nvim_get_current_buf(), function(err)
      report(err)
      if not err then
        backend.next_file(s)
      end
    end)
  end, "mark the file reviewed, then go to the next")
  add("submit", "n", function()
    gr.submit()
  end, "submit the review")
  return out
end

--- Sets up both backends' autocmds. codediff's only listen for its events, so it is not loaded.
function M.setup(group)
  require("gr.diff.codediff").setup(group)
  require("gr.diff.native").setup(group)
  -- :q in a view quits it whole, rather than one of its windows, leaving the rest, as the file
  -- panel. Not a float in it, as a thread, nor the last tab, which :q quits Neovim from.
  vim.api.nvim_create_autocmd("QuitPre", {
    group = group,
    callback = function()
      local tab = vim.api.nvim_get_current_tabpage()
      local floating = vim.api.nvim_win_get_config(0).relative ~= ""
      if not where.sessions[tab] or floating or #vim.api.nvim_list_tabpages() < 2 then
        return
      end
      vim.schedule(function()
        if vim.api.nvim_tabpage_is_valid(tab) then
          local ok, err = pcall(vim.cmd.tabclose, vim.api.nvim_tabpage_get_number(tab))
          if not ok then
            report(err)
          end
        end
      end)
    end,
  })
end

return M
