-- Diff views through codediff.nvim. The change's whole diff is :CodeDiff <base>, the base against the
-- worktree, and a commit's :CodeDiff <parent> <commit>. codediff names a file at a commit
-- codediff:///<root>///<sha>/<path>, which gr.where reads.
local render = require("gr.render")
local where = require("gr.where")

local M = {}

-- The session of the view being opened, until codediff says which tab it is in.
local pending

function M.open(s, cb)
  pending = s
  local cmd = "CodeDiff " .. s.from .. (s.to and (" " .. s.to) or "")
  local ok, err = pcall(vim.cmd, cmd)
  if not ok then
    pending = nil
    return cb(tostring(err))
  end
  cb()
end

function M.next_file()
  require("codediff").next_file()
end

--- Binds the view's keys on the tab's buffers, which change with the file shown, and draws them.
local function attach(tab)
  local s = where.sessions[tab]
  if not s or not vim.api.nvim_tabpage_is_valid(tab) then
    return
  end
  local lifecycle = require("codediff.ui.lifecycle")
  for _, k in ipairs(require("gr.diff").keymaps(s, M)) do
    lifecycle.set_tab_keymap(tab, k.mode, k.lhs, k.fn, { desc = k.desc })
  end
  for _, win in ipairs(vim.api.nvim_tabpage_list_wins(tab)) do
    render.buffer(vim.api.nvim_win_get_buf(win))
  end
end

function M.setup(group)
  local function on(pattern, fn)
    vim.api.nvim_create_autocmd("User", { group = group, pattern = pattern, callback = fn })
  end
  -- Also fired when codediff rebuilds a view, as on a layout toggle.
  on("CodeDiffOpen", function(ev)
    local tab = ev.data.tabpage
    if pending then
      pending.tab = tab
      where.sessions[tab] = pending
      pending = nil
    end
    vim.schedule(function()
      attach(tab)
    end)
  end)
  on("CodeDiffFileSelect", function(ev)
    vim.schedule(function()
      attach(ev.data.tabpage)
    end)
  end)
  on("CodeDiffVirtualFileLoaded", function(ev)
    vim.schedule(function()
      if vim.api.nvim_buf_is_valid(ev.data.buf) then
        render.buffer(ev.data.buf)
      end
    end)
  end)
  on("CodeDiffClose", function(ev)
    local s = where.sessions[ev.data.tabpage]
    where.sessions[ev.data.tabpage] = nil
    if s then
      -- The worktree's buffers show threads on both sides again.
      vim.schedule(function()
        render.repo(s.root)
      end)
    end
  end)
end

return M
