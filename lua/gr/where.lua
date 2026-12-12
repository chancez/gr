-- Where a buffer is in a change: its file, the side of the diff it shows, and whether it is the
-- file as committed in a revision or as it is in the worktree.
local repo = require("gr.repo")

local M = {}

---@class gr.Session a diff view open in a tab
---@field root string
---@field from string the old side's commit
---@field to? string the new side's commit, nil for the worktree
---@field commit? string the commit viewed, nil for the change's whole diff
---@field files table[] the diff's files, from gr diff
---@field tab? integer

---@type table<integer, gr.Session>
M.sessions = {}

--- The root, revision, and path of a buffer of a file at a revision, as codediff and the native
--- view name them.
local function parse(name)
  for _, scheme in ipairs({ "codediff", "gr" }) do
    local root, rev, path = name:match("^" .. scheme .. ":///(.-)///(%x+)/(.+)$")
    if root then
      return vim.uv.fs_realpath(root) or root, rev, path
    end
  end
end

--- The name of a buffer showing path at rev, as parse reads it.
function M.name(root, rev, path)
  return "gr:///" .. root .. "///" .. rev .. "/" .. path
end

--- The session of the diff view showing buf, if any.
---@return gr.Session?
function M.session_of(buf)
  local ok, lifecycle = pcall(require, "codediff.ui.lifecycle")
  if ok and lifecycle.find_tabpage_by_buffer then
    local tab = lifecycle.find_tabpage_by_buffer(buf)
    if tab and M.sessions[tab] then
      return M.sessions[tab]
    end
  end
  local tabs = { vim.api.nvim_get_current_tabpage() }
  vim.list_extend(tabs, vim.tbl_keys(M.sessions))
  for _, tab in ipairs(tabs) do
    local s = M.sessions[tab]
    if s and vim.api.nvim_tabpage_is_valid(tab) then
      for _, win in ipairs(vim.api.nvim_tabpage_list_wins(tab)) do
        if vim.api.nvim_win_get_buf(win) == buf then
          return s
        end
      end
    end
  end
end

---@class gr.Where
---@field root string
---@field path string
---@field side "new"|"old"
---@field rev? string the commit whose content the buffer shows, nil for the worktree's file
---@field commit? string the commit a comment goes on, nil for the whole diff
---@field session? gr.Session

--- Where buffer buf is, or nil for a buffer of no file in a repository. A file at a revision is
--- only placed within a diff view.
---@return gr.Where?
function M.where(buf)
  local root, rev, path = parse(vim.api.nvim_buf_get_name(buf))
  if root then
    local s = M.session_of(buf)
    if not s or s.root ~= root then
      return nil
    end
    return {
      root = root,
      path = path,
      rev = rev,
      side = rev == s.from and "old" or "new",
      commit = s.commit,
      session = s,
    }
  end
  root, path = repo.locate(buf)
  if not root then
    return nil
  end
  local s = M.session_of(buf)
  if s and s.root ~= root then
    s = nil
  end
  return { root = root, path = path, side = "new", commit = s and s.commit, session = s }
end

--- The repository of buffer buf, or of the working directory for a buffer of no file in one.
function M.root(buf)
  local w = M.where(buf or vim.api.nvim_get_current_buf())
  if w then
    return w.root
  end
  local root = vim.fs.root(vim.fn.getcwd(), ".git")
  return root and (vim.uv.fs_realpath(root) or root)
end

return M
