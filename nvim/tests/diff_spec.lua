local h = require("helpers")
local config = require("gr.config")
local gr = require("gr")
local render = require("gr.render")
local where = require("gr.where")

local T = {}

--- Opens :Gr diff with args in the native view and waits for both sides, returning the session and
--- its left and right buffers.
local function open(args)
  config.options.diff.backend = "native"
  vim.cmd("Gr diff " .. (args or ""))
  h.wait(function()
    local s = where.sessions[vim.api.nvim_get_current_tabpage()]
    return s and vim.api.nvim_buf_line_count(vim.api.nvim_win_get_buf(s.left_win)) > 1
  end, "diff view")
  local s = where.sessions[vim.api.nvim_get_current_tabpage()]
  return s, vim.api.nvim_win_get_buf(s.left_win), vim.api.nvim_win_get_buf(s.right_win)
end

local function comment(buf, first, last, body)
  local err, target = h.await(function(cb)
    gr.locate_lines(buf, first, last, cb)
  end)
  assert(not err, err)
  local perr, t = h.await(function(cb)
    gr.post(target, body, false, cb)
  end)
  assert(not perr, perr)
  return t
end

local function name(buf)
  return vim.api.nvim_buf_get_name(buf)
end

T["the change's diff comments on the old side, drawn on that side alone"] = function()
  local dir = h.repo()
  local base = h.run(dir, { "git", "rev-parse", "main" })
  vim.cmd.edit(dir .. "/a.txt")
  local s, left, right = open()
  h.eq(
    { "gr:///" .. dir .. "///" .. base .. "/a.txt", dir .. "/a.txt", true, true },
    { name(left), name(right), vim.wo[s.left_win].diff, vim.wo[s.right_win].diff }
  )

  local t = comment(left, 3, 3, "Lower case was fine.")
  h.eq(
    { scope = "diff", side = "old", lines = { "three" } },
    { scope = t.location.scope, side = t.location.side, lines = t.location.lines }
  )
  h.wait(function()
    return #render.rows(left) == 1
  end, "drawn on the left")
  h.eq({ "3: v * #1 open draft", "3: | Tester  DATE (draft)", "3: |   Lower case was fine." }, h.virt_lines(left))
  h.eq({}, render.rows(right))

  -- Out of the view, the file's buffer has it on the line that replaced it.
  vim.cmd.tabclose()
  h.wait(function()
    return #render.rows(right) == 1
  end, "drawn in the file's buffer")
  h.eq(
    { "3: v * #1 open draft on removed lines", "3: | Tester  DATE (draft)", "3: |   Lower case was fine." },
    h.virt_lines(right)
  )
end

T["a commit's diff comments on the commit"] = function()
  local dir = h.repo()
  local head = h.run(dir, { "git", "rev-parse", "HEAD" })
  vim.cmd.edit(dir .. "/a.txt")
  local _, _, right = open("HEAD")
  h.eq("gr:///" .. dir .. "///" .. head .. "/a.txt", name(right))
  local t = comment(right, 3, 3, "In this commit.")
  h.eq(
    { scope = "commit", commit = head, side = "new" },
    { scope = t.location.scope, commit = t.location.commit, side = t.location.side }
  )
  h.wait(function()
    return #render.rows(right) == 1
  end, "drawn")
  -- Lines out of the commit's hunks are refused.
  local err = h.await(function(cb)
    gr.locate_lines(right, 8, 8, cb)
  end)
  h.eq("lines 8-8 of a.txt are not in commit " .. head:sub(1, 8), err)
end

T["mark_next marks the file reviewed and shows the next"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local s, _, right = open()
  vim.api.nvim_set_current_win(s.right_win)
  vim.api.nvim_feedkeys(vim.keycode(config.options.diff.keys.mark_next), "x", false)
  h.wait(function()
    return name(vim.api.nvim_win_get_buf(s.right_win)) == dir .. "/b.txt"
  end, "next file")
  h.eq({ "a.txt" }, h.gr(dir, { "change", "show" }).reviewed.diff)
  h.eq(dir .. "/a.txt", name(right))
end

T[":q in a view closes all of it"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local tabs = #vim.api.nvim_list_tabpages()
  open()
  h.eq(tabs + 1, #vim.api.nvim_list_tabpages())
  vim.cmd.quit()
  h.wait(function()
    return #vim.api.nvim_list_tabpages() == tabs
  end, "the view's tab closed")
end

return T
