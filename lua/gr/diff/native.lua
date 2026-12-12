-- Diff views in Neovim's diff mode, for when codediff.nvim is not installed: a tab with the old side
-- on the left and the new on the right, one file at a time.
local cli = require("gr.cli")
local render = require("gr.render")
local where = require("gr.where")

local M = {}

--- A read-only buffer of path at rev, filled in once git has read it.
local function revision_buffer(s, rev, path)
  local name = where.name(s.root, rev, path)
  local buf = vim.fn.bufnr(name)
  if buf ~= -1 then
    return buf
  end
  buf = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_buf_set_name(buf, name)
  vim.bo[buf].modifiable = false
  -- Syntax without the FileType autocmds, which would attach language servers to it.
  local ft = vim.filetype.match({ filename = path })
  if ft and not pcall(vim.treesitter.start, buf, vim.treesitter.language.get_lang(ft) or ft) then
    vim.bo[buf].syntax = ft
  end
  cli.file_at(s.root, rev, path, function(lines)
    if not vim.api.nvim_buf_is_valid(buf) then
      return
    end
    vim.bo[buf].modifiable = true
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
    vim.bo[buf].modifiable = false
    vim.bo[buf].modified = false
    for _, win in ipairs(vim.fn.win_findbuf(buf)) do
      vim.api.nvim_win_call(win, vim.cmd.diffupdate)
    end
    render.buffer(buf)
  end)
  return buf
end

local function set_keys(s, buf)
  s.mapped = s.mapped or {}
  for _, k in ipairs(require("gr.diff").keymaps(s, M)) do
    vim.keymap.set(k.mode, k.lhs, k.fn, { buffer = buf, desc = k.desc, nowait = true })
    table.insert(s.mapped, { buf = buf, mode = k.mode, lhs = k.lhs })
  end
  for lhs, dir in pairs({ ["]f"] = 1, ["[f"] = -1 }) do
    vim.keymap.set("n", lhs, function()
      M.step(s, dir)
    end, { buffer = buf, desc = dir > 0 and "gr: next file" or "gr: previous file" })
    table.insert(s.mapped, { buf = buf, mode = "n", lhs = lhs })
  end
end

--- Shows file i of the session's files.
local function show(s, i)
  local f = s.files[i]
  s.index = i
  local left = revision_buffer(s, s.from, f.old_path or f.path)
  local right
  if s.to then
    right = revision_buffer(s, s.to, f.path)
  else
    right = vim.fn.bufadd(vim.fs.joinpath(s.root, f.path))
    vim.fn.bufload(right)
    vim.bo[right].buflisted = true
  end
  for win, buf in pairs({ [s.left_win] = left, [s.right_win] = right }) do
    vim.api.nvim_win_call(win, function()
      vim.cmd.diffoff()
      vim.api.nvim_win_set_buf(win, buf)
      vim.cmd.diffthis()
    end)
    set_keys(s, buf)
  end
  render.buffer(left)
  render.buffer(right)
end

--- Moves dir files on from the one shown, wrapping around.
function M.step(s, dir)
  if vim.api.nvim_tabpage_is_valid(s.tab) then
    show(s, (s.index - 1 + dir) % #s.files + 1)
  end
end

function M.next_file(s)
  M.step(s, 1)
end

function M.open(s, cb)
  local current = where.where(vim.api.nvim_get_current_buf())
  local index = 1
  for i, f in ipairs(s.files) do
    if current and (f.path == current.path or f.old_path == current.path) then
      index = i
    end
  end
  vim.cmd.tabnew()
  local empty = vim.api.nvim_get_current_buf()
  s.tab = vim.api.nvim_get_current_tabpage()
  where.sessions[s.tab] = s
  s.right_win = vim.api.nvim_get_current_win()
  vim.cmd("leftabove vsplit")
  s.left_win = vim.api.nvim_get_current_win()
  show(s, index)
  vim.api.nvim_set_current_win(s.right_win)
  if vim.api.nvim_buf_is_valid(empty) and vim.fn.bufwinid(empty) == -1 then
    vim.api.nvim_buf_delete(empty, { force = true })
  end
  cb()
end

function M.setup(group)
  -- A closed view's keys leave the worktree's buffers, which show threads on both sides again.
  vim.api.nvim_create_autocmd("TabClosed", {
    group = group,
    callback = function()
      for tab, s in pairs(where.sessions) do
        if s.mapped and not vim.api.nvim_tabpage_is_valid(tab) then
          where.sessions[tab] = nil
          for _, m in ipairs(s.mapped) do
            if vim.api.nvim_buf_is_valid(m.buf) then
              pcall(vim.keymap.del, m.mode, m.lhs, { buffer = m.buf })
            end
          end
          render.repo(s.root)
        end
      end
    end,
  })
end

return M
