-- gr's entries in the right-click menu, Neovim's PopUp, for what was clicked: a thread and its
-- comment, the lines, the file, and the change, as the TUI's menus offer. They are made again each
-- time the menu opens, on MenuPopup, first in it and apart from Neovim's own.
local config = require("gr.config")
local render = require("gr.render")
local repo = require("gr.repo")
local where = require("gr.where")

local M = {}

-- The entries in the menu now: their names, and what each runs, by number.
local names = {}
local actions = {}

--- A menu entry's name escaped for :menu, where spaces, dots, and | end it and & marks a key.
local function escape(label)
  return (label:gsub("&", "&&"):gsub("([ .|\\])", "\\%1"))
end

--- Runs entry n.
function M.run(n)
  local fn = actions[n]
  if fn then
    fn()
  end
end

local function clear()
  for _, name in ipairs(names) do
    pcall(vim.cmd, "aunmenu PopUp." .. name)
  end
  names, actions = {}, {}
end

--- The entries for what was clicked, each { label, fn }, or "-" between groups.
function M.entries()
  local gr = require("gr")
  local out = {}
  local function add(label, fn)
    table.insert(out, { label, fn })
  end
  local pos = vim.fn.getmousepos()
  local win = (pos.winid ~= 0 and vim.api.nvim_win_is_valid(pos.winid)) and pos.winid or vim.api.nvim_get_current_win()
  local buf = vim.api.nvim_win_get_buf(win)
  local w = where.where(buf)
  if not w then
    return out
  end
  local r = repo.get(w.root)

  -- A thread: its box under the mouse, else the one on the line, which the click moved to.
  local ref, _, _, comment_id = render.hit(pos)
  ref = ref or gr.thread_at_cursor()
  local t = ref and repo.thread(r, ref)
  if t then
    add("Reply to #" .. ref, function()
      gr.reply_box(ref)
    end)
    local verb = t.state == "resolved" and "reopen" or "resolve"
    add((verb == "resolve" and "Resolve #" or "Reopen #") .. ref, function()
      gr.state(verb, ref)
    end)
    if t.state == "open" then
      add("Mark #" .. ref .. " addressed", function()
        gr.state("address", ref)
      end)
    end
    add("Open #" .. ref, function()
      gr.thread(ref)
    end)
    local view = render.view(w.root, ref)
    add((view == "folded" and "Unfold #" or "Fold #") .. ref, function()
      render.toggle_view(w.root, ref, "folded")
    end)
    if view ~= "folded" then
      add((view == "expanded" and "Show less of #" or "Show all of #") .. ref, function()
        render.toggle_view(w.root, ref, "expanded")
      end)
    end
    for _, c in ipairs(comment_id and t.comments or {}) do
      if c.id == comment_id then
        local whose = c.author.name .. "'s comment"
        add("Copy " .. whose, function()
          gr.act(w.root, ref, "copy:" .. c.id)
        end)
        if r.me and c.author.name == r.me then
          add("Edit my comment", function()
            gr.act(w.root, ref, "edit:" .. c.id)
          end)
          add("Delete my comment", function()
            gr.act(w.root, ref, "delete:" .. c.id)
          end)
        end
      end
    end
    table.insert(out, "-")
  end

  -- The lines: the selection, or the line the click moved to.
  if vim.api.nvim_win_get_buf(vim.api.nvim_get_current_win()) == buf then
    local mode = vim.fn.mode()
    local first, last = vim.fn.line("."), vim.fn.line(".")
    if mode == "v" or mode == "V" or mode == "\22" then
      first, last = math.min(vim.fn.line("v"), vim.fn.line(".")), math.max(vim.fn.line("v"), vim.fn.line("."))
    end
    add(first == last and ("Comment on line " .. first) or ("Comment on lines " .. first .. "-" .. last), function()
      gr.comment(first, last, buf)
    end)
  end
  add("Comment on " .. w.path, function()
    vim.api.nvim_set_current_win(win)
    gr.comment_file()
  end)
  local f = not w.commit and repo.file_in(r.diff, w.path)
  if f then
    add(f.reviewed and ("Mark " .. w.path .. " unreviewed") or ("Mark " .. w.path .. " reviewed"), function()
      gr.mark(not f.reviewed, buf)
    end)
  end
  table.insert(out, "-")

  if r.change then
    add("Comment on change #" .. r.change.seq, gr.comment_change)
    add("Threads of change #" .. r.change.seq, function()
      gr.command({ fargs = { "threads" } })
    end)
    add("Diff of change #" .. r.change.seq, function()
      require("gr.diff").open()
    end)
    add("Submit review...", function()
      gr.submit()
    end)
    add("Pull reviews from GitHub", function()
      gr.pull()
    end)
  end
  -- No separator after the last group.
  while out[#out] == "-" do
    table.remove(out)
  end
  return out
end

--- Puts the entries for what was clicked first in the menu, with a separator under them.
function M.build()
  clear()
  local entries = M.entries()
  if #entries == 0 then
    return
  end
  table.insert(entries, "-")
  for i, e in ipairs(entries) do
    -- Before Neovim's own, which are 500.
    local priority = "1." .. i
    if e == "-" then
      local name = "-gr" .. i .. "-"
      vim.cmd("anoremenu " .. priority .. " PopUp." .. name .. " <Nop>")
      table.insert(names, name)
    else
      local n = #actions + 1
      actions[n] = e[2]
      local name = escape("gr: " .. e[1])
      vim.cmd("anoremenu " .. priority .. " PopUp." .. name .. " <Cmd>lua require('gr.menu').run(" .. n .. ")<CR>")
      table.insert(names, name)
    end
  end
end

function M.setup(group)
  vim.api.nvim_create_autocmd("MenuPopup", {
    group = group,
    desc = "gr's entries in the right-click menu",
    callback = function()
      if config.options.menu then
        -- Its errors would stop the menu opening.
        local ok, err = pcall(M.build)
        if not ok then
          vim.notify("gr: " .. tostring(err), vim.log.levels.ERROR)
        end
      else
        clear()
      end
    end,
  })
end

return M
