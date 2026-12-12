-- Runs with codediff.nvim, when CODEDIFF_DIR names it.
local h = require("helpers")
local config = require("gr.config")
local gr = require("gr")
local render = require("gr.render")
local where = require("gr.where")

if not vim.env.CODEDIFF_DIR then
  return {}
end

local T = {}

--- Opens :Gr diff with args through codediff and waits for both sides, returning the session and
--- the original and modified buffers.
local function open(args)
  config.options.diff.backend = "codediff"
  vim.cmd("Gr diff " .. (args or ""))
  local lifecycle = require("codediff.ui.lifecycle")
  h.wait(function()
    local tab = vim.api.nvim_get_current_tabpage()
    local o, m = lifecycle.get_buffers(tab)
    local function filled(buf)
      return buf and vim.api.nvim_buf_is_valid(buf) and vim.api.nvim_buf_line_count(buf) > 1
    end
    return where.sessions[tab] and filled(o) and filled(m)
  end, "codediff view")
  local tab = vim.api.nvim_get_current_tabpage()
  return where.sessions[tab], lifecycle.get_buffers(tab)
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

T["the change's diff puts the file on the new side, and comments on both"] = function()
  local dir = h.repo()
  local base = h.run(dir, { "git", "rev-parse", "main" })
  vim.cmd.edit(dir .. "/a.txt")
  local _, old, new = open()
  h.eq(
    { "codediff:///" .. dir .. "///" .. base .. "/a.txt", dir .. "/a.txt" },
    { vim.api.nvim_buf_get_name(old), vim.api.nvim_buf_get_name(new) }
  )

  local o = comment(old, 3, 3, "Was lower.")
  local n = comment(new, 3, 3, "Is upper.")
  h.eq(
    { { "diff", "old" }, { "diff", "new" } },
    { { o.location.scope, o.location.side }, { n.location.scope, n.location.side } }
  )
  h.wait(function()
    return #render.rows(old) == 1 and #render.rows(new) == 1
  end, "one thread on each side")
  h.eq({ "3: v * #1 open draft", "3: | Tester  DATE (draft)", "3: |   Was lower." }, h.virt_lines(old))
  h.eq("gr: next thread", vim.fn.maparg("]t", "n", false, true).desc)
end

T["a commit's diff comments on the commit"] = function()
  local dir = h.repo()
  local head = h.run(dir, { "git", "rev-parse", "HEAD" })
  vim.cmd.edit(dir .. "/a.txt")
  local _, _, new = open("HEAD")
  h.eq("codediff:///" .. dir .. "///" .. head .. "/a.txt", vim.api.nvim_buf_get_name(new))
  local t = comment(new, 3, 3, "In this commit.")
  h.eq({ "commit", head }, { t.location.scope, t.location.commit })
end

return T
