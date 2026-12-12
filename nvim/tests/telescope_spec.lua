-- Runs with telescope.nvim, when TELESCOPE_DIR and PLENARY_DIR name it and plenary.
local h = require("helpers")
local gr = require("gr")

if not (vim.env.TELESCOPE_DIR and vim.env.PLENARY_DIR) then
  return {}
end

local T = {}

--- The open picker, once its results are in.
local function picker(count)
  local state = require("telescope.actions.state")
  local p
  h.wait(function()
    local buf = vim.api.nvim_get_current_buf()
    p = vim.bo[buf].filetype == "TelescopePrompt" and state.get_current_picker(buf)
    return p and p.manager and p.manager:num_results() == count
  end, count .. " results")
  return p
end

local function displays(p)
  local out = {}
  for entry in p.manager:iter() do
    table.insert(out, type(entry.display) == "string" and entry.display or entry.ordinal)
  end
  table.sort(out)
  return out
end

T["threads lists the unresolved ones and goes to the chosen one"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/b.txt")
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Upper?" })
  h.gr(dir, { "comment", "--publish", "-p", "b.txt", "-l", "1", "-m", "Done." })
  h.run(dir, { vim.env.GR_BIN or "gr", "-C", dir, "resolve", "2" })
  h.await(function(cb)
    gr.refresh(dir, cb)
  end)
  require("gr.telescope").threads()
  local p = picker(1)
  h.eq({ "#1 open      a.txt:3  Tester: Upper?" }, displays(p))
  vim.api.nvim_feedkeys(vim.keycode("<CR>"), "x", false)
  h.wait(function()
    return vim.api.nvim_buf_get_name(0) == dir .. "/a.txt"
  end, "a.txt open")
  h.eq(3, vim.api.nvim_win_get_cursor(0)[1])
end

T["files lists the change's files"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  h.gr(dir, { "mark", "-p", "b.txt" })
  h.await(function(cb)
    gr.refresh(dir, cb)
  end)
  require("gr.telescope").files()
  h.eq({ "[ ] modified +1    -1    a.txt", "[x] added    +1    -0    b.txt" }, displays(picker(2)))
  vim.api.nvim_feedkeys(vim.keycode("<Esc>"), "x", false)
end

return T
