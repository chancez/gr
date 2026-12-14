local h = require("helpers")
local gr = require("gr")
local render = require("gr.render")

local T = {}

local here = vim.fs.dirname(vim.fs.abspath(debug.getinfo(1, "S").source:sub(2)))

--- Puts a gh on PATH that finds pull request 7 by number alone, and answers for it with pr.json,
--- for the length of fn.
local function with_gh(fn)
  local bin = vim.fn.tempname()
  vim.fn.mkdir(bin, "p")
  vim.fn.writefile({
    "#!/bin/sh",
    'if [ "$1" = pr ]; then',
    '  [ "$3" = 7 ] && echo https://github.com/acme/widgets/pull/7 && exit 0',
    '  echo "no pull requests found for branch \\"$3\\"" >&2; exit 1',
    "fi",
    "cat " .. vim.fn.shellescape(here .. "/pr.json"),
  }, bin .. "/gh")
  vim.fn.setfperm(bin .. "/gh", "rwxr-xr-x")
  local path, input, notify = vim.env.PATH, vim.ui.input, vim.notify
  vim.env.PATH = bin .. ":" .. path
  local ok, err = pcall(fn)
  vim.env.PATH, vim.ui.input, vim.notify = path, input, notify
  if not ok then
    error(err, 0)
  end
end

T["pulls a pull request's threads, asking for one when the branch has none"] = function()
  with_gh(function()
    local dir = h.repo()
    vim.cmd.edit(dir .. "/a.txt")
    local buf = vim.api.nvim_get_current_buf()
    local prompts, notes = {}, {}
    vim.ui.input = function(opts, cb)
      table.insert(prompts, opts.prompt)
      cb(" 7 ")
    end
    vim.notify = function(msg)
      table.insert(notes, msg)
    end

    gr.command({ fargs = { "pull" } })
    h.wait(function()
      return #render.rows(buf) == 1
    end, "thread drawn")
    h.eq({ "no pull request for feature; link one (number or URL): " }, prompts)
    h.eq({
      "gr: pulling from GitHub...",
      "gr: pulling from GitHub...",
      "gr: pulled acme/widgets#7: 1 review, 1 thread, 1 comment",
    }, notes)
    h.eq({
      "3: v o #1 open",
      "3: | alice  DATE",
      "3: |   Why upper case?",
    }, h.virt_lines(buf))

    -- Again, from the pull request it was pulled from, with nothing new.
    notes = {}
    gr.command({ fargs = { "pull" } })
    h.wait(function()
      return #notes == 2
    end, "pulled again")
    h.eq({
      "gr: pulling from GitHub...",
      "gr: pulled acme/widgets#7: 0 reviews, 0 threads, 0 comments",
    }, notes)
    h.eq(1, #prompts)
  end)
end

return T
