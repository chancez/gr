local h = require("helpers")
local gr = require("gr")
local menu = require("gr.menu")
local render = require("gr.render")

local T = {}

--- gr's entries in the PopUp menu, by name.
local function entries()
  local out = {}
  for line in vim.fn.execute("menu PopUp"):gmatch("[^\n]+") do
    local name = line:match("^%s+%d+ (gr: .+)$")
    if name then
      table.insert(out, name)
    end
  end
  return out
end

T["the right-click menu has entries for the thread, the lines, the file, and the change"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Why?" })
  h.await(function(cb)
    gr.refresh(dir, cb)
  end)
  h.wait(function()
    return #render.rows(buf) == 1
  end, "drawn")
  vim.api.nvim_win_set_cursor(0, { 3, 0 })
  vim.api.nvim_exec_autocmds("MenuPopup", {})
  h.eq({
    "gr: Reply to #1",
    "gr: Resolve #1",
    "gr: Mark #1 addressed",
    "gr: Open #1",
    "gr: Fold #1",
    "gr: Show all of #1",
    "gr: Comment on line 3",
    "gr: Comment on a.txt",
    "gr: Mark a.txt reviewed",
    "gr: Comment on change #1",
    "gr: Threads of change #1",
    "gr: Diff of change #1",
    "gr: Submit review...",
    "gr: Pull reviews from GitHub",
  }, entries())

  -- Resolve, the second, runs as the entry would.
  menu.run(2)
  h.wait(function()
    return h.gr(dir, { "thread", "1" }).state == "resolved"
  end, "resolved")

  -- Off a thread, the menu has the lines, file, and change alone, the old entries gone.
  vim.api.nvim_win_set_cursor(0, { 1, 0 })
  vim.api.nvim_exec_autocmds("MenuPopup", {})
  h.eq("gr: Comment on line 1", entries()[1])
end

return T
