local h = require("helpers")
local render = require("gr.render")

local T = {}

local function float()
  for _, win in ipairs(vim.api.nvim_list_wins()) do
    if vim.api.nvim_win_get_config(win).relative ~= "" then
      return win
    end
  end
end

local function wait_float(what)
  h.wait(function()
    return float() ~= nil and vim.api.nvim_get_current_win() == float()
  end, what)
  return float()
end

local function keys(s)
  vim.api.nvim_feedkeys(vim.keycode(s), "x", false)
end

--- Writes body into the comment box and presses key. Typing it would race the box's startinsert,
--- which only applies once the test yields to the main loop.
local function write(body, key)
  vim.api.nvim_buf_set_lines(0, 0, -1, false, vim.split(body, "\n"))
  vim.cmd.stopinsert()
  keys(key)
end

T[":Gr comment opens a box that <M-s> publishes, and :Gr thread shows it"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  vim.cmd("3Gr comment")
  local win = wait_float("comment box")
  h.eq(" Comment on a.txt:3 ", vim.api.nvim_win_get_config(win).title[1][1])
  write("Shouting?", "<M-s>")
  h.wait(function()
    return #render.rows(buf) == 1
  end, "thread drawn")
  h.eq(false, h.gr(dir, { "thread", "1" }).draft)

  vim.api.nvim_win_set_cursor(0, { 3, 0 })
  vim.cmd("Gr thread")
  win = wait_float("thread")
  local text = vim.api.nvim_buf_get_lines(vim.api.nvim_win_get_buf(win), 0, -1, false)
  text[7] = text[7]:gsub("%d%d%d%d%-%d%d%-%d%d %d%d:%d%d", "DATE")
  -- Laid out as inline: the header in its state's color, then each author, the time, and the
  -- comment indented under them, with buttons on the author's own.
  h.eq({ "o #1 open", "a.txt:3", "```text", "THREE", "```", "", "Tester  DATE   edit    delete ", "  Shouting?" }, text)
  keys("x")
  h.wait(function()
    return h.gr(dir, { "thread", "1" }).state == "resolved"
  end, "resolved")
end

T[":Gr comment on a range"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  vim.cmd("2,4Gr comment")
  wait_float("comment box")
  write("Three lines.", "<C-s>")
  h.wait(function()
    local ok, t = pcall(h.gr, dir, { "thread", "1" })
    return ok and t
  end, "thread")
  local loc = h.gr(dir, { "thread", "1" }).location
  h.eq({ 2, 4, true }, { loc.start_line, loc.end_line, h.gr(dir, { "thread", "1" }).draft })
end

T[":Gr comment opens the box before running gr, when the repository is loaded"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local _, r = h.await(function(cb)
    require("gr.repo").load(dir, { force = true }, cb)
  end)
  h.wait(function()
    return require("gr.cli").cached(dir, r.head, "a.txt")
  end, "the head's a.txt read")
  local cli = require("gr.cli")
  local gr, calls = cli.gr, {}
  cli.gr = function(root, args, opts, cb)
    table.insert(calls, args[1])
    return gr(root, args, opts, cb)
  end
  local ok, err = pcall(function()
    vim.cmd("3Gr comment")
    -- Opened in this same turn of the loop, with only the reload started, not waited on.
    h.eq({ true, { "change" } }, { float() ~= nil, calls })
    -- The reload runs meanwhile, and posting goes after it.
    write("Quick.", "<C-s>")
    h.wait(function()
      local found, t = pcall(h.gr, dir, { "thread", "1" })
      return found and t
    end, "thread")
  end)
  cli.gr = gr
  assert(ok, err)
end

T["a thread's float is as tall as its comments wrapped"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local body = string.rep("word ", 60)
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", body })
  vim.api.nvim_win_set_cursor(0, { 3, 0 })
  require("gr").refresh(dir, function() end)
  h.wait(function()
    return #render.rows(vim.api.nvim_get_current_buf()) == 1
  end, "drawn")
  vim.cmd("Gr thread")
  local win = wait_float("thread")
  local width = vim.api.nvim_win_get_width(win)
  h.eq(true, vim.wo[win].breakindent, "wrapped lines keep their indent")
  -- The winbar, header, location, the fence and its line, a blank, the author, and the body
  -- wrapped, indented.
  h.eq(8 + #render.wrap("  " .. vim.trim(body), width), vim.api.nvim_win_get_height(win))
end

T["the comment box opens under the lines, highlights them, and asks before discarding"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  local src = vim.api.nvim_get_current_win()
  vim.cmd("2,3Gr comment")
  local win = wait_float("comment box")
  -- Under line 3, whose screen row is where the box's border starts.
  h.eq(vim.fn.screenpos(src, 3, 1).row, vim.api.nvim_win_get_config(win).row)
  local ns = vim.api.nvim_create_namespace("gr.compose")
  local marks = vim.api.nvim_buf_get_extmarks(buf, ns, 0, -1, { details = true })
  h.eq(
    { { 1, 2, "GrComposing" } },
    vim.tbl_map(function(m)
      return { m[2], m[4].end_row, m[4].line_hl_group }
    end, marks)
  )

  local confirm = vim.fn.confirm
  local asked = 0
  local answer = 2
  vim.fn.confirm = function()
    asked = asked + 1
    return answer
  end
  local ok, err = pcall(function()
    vim.api.nvim_buf_set_lines(0, 0, -1, false, { "Half written." })
    vim.cmd.stopinsert()
    -- Keep editing.
    keys("q")
    h.eq({ 1, true }, { asked, vim.api.nvim_win_is_valid(win) })
    -- Closed some other way, it is kept for next time.
    vim.api.nvim_win_close(win, true)
    h.eq({}, vim.api.nvim_buf_get_extmarks(buf, ns, 0, -1, {}))
    vim.api.nvim_set_current_win(src)
    vim.cmd("2,3Gr comment")
    win = wait_float("comment box again")
    h.eq({ "Half written." }, vim.api.nvim_buf_get_lines(vim.api.nvim_win_get_buf(win), 0, -1, false))
    -- Discarded, it is gone.
    vim.cmd.stopinsert()
    answer = 1
    keys("q")
    h.eq({ 2, false }, { asked, vim.api.nvim_win_is_valid(win) })
    vim.cmd("2,3Gr comment")
    win = wait_float("comment box, empty")
    h.eq({ "" }, vim.api.nvim_buf_get_lines(vim.api.nvim_win_get_buf(win), 0, -1, false))
  end)
  vim.fn.confirm = confirm
  assert(ok, err)
end

T[":Gr submit! and the picker's no-summary verdicts submit without asking for one"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  -- Submitted reviews: change show lists the draft too.
  local function reviews()
    local out = {}
    for _, r in ipairs(h.gr(dir, { "change", "show" }).reviews) do
      if r.state == "submitted" then
        table.insert(out, { r.verdict, r.body or "" })
      end
    end
    return out
  end
  h.gr(dir, { "comment", "-p", "a.txt", "-l", "3", "-m", "x" })
  vim.cmd("Gr submit! approve")
  h.wait(function()
    return #reviews() == 1
  end, "submitted")
  h.eq(nil, float())

  local select = vim.ui.select
  local offered
  vim.ui.select = function(items, opts, on_choice)
    offered = vim.tbl_map(opts.format_item, items)
    on_choice(items[6])
  end
  local ok, err = pcall(function()
    h.gr(dir, { "comment", "-p", "a.txt", "-l", "3", "-m", "y" })
    vim.cmd("Gr submit")
    h.wait(function()
      return #reviews() == 2
    end, "submitted again")
  end)
  vim.ui.select = select
  assert(ok, err)
  h.eq(
    {
      "approve",
      "request changes",
      "comment",
      "approve, no summary",
      "request changes, no summary",
      "comment, no summary",
    },
    offered
  )
  h.eq({ { "approve", "" }, { "comment", "" } }, reviews())
end

T["a reply opens under its thread, and the thread's buttons are clickable"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Why?" })
  require("gr").refresh(dir, function() end)
  h.wait(function()
    return #render.rows(vim.api.nvim_get_current_buf()) == 1
  end, "drawn")
  vim.api.nvim_win_set_cursor(0, { 3, 0 })
  vim.cmd("Gr thread")
  local thread = wait_float("thread")
  -- Each button is a click region calling GrButtonClick with its number.
  local bar = vim.wo[thread].winbar
  local ids = {}
  -- Each is drawn as the TUI's: label, then the key that does the same.
  for id, label, key in bar:gmatch("%%(%d+)@v:lua%.GrButtonClick@%%#GrButton# (.-) %%#GrButtonKey#(.-) ") do
    ids[key .. " " .. label] = tonumber(id)
  end
  local labels = vim.tbl_keys(ids)
  table.sort(labels)
  -- The thread's own; editing and deleting are on each comment.
  h.eq({ "a address", "q close", "r reply", "x resolve" }, labels, "buttons")

  keys("r")
  local reply = wait_float("reply box")
  h.eq(true, reply ~= thread and vim.api.nvim_win_is_valid(thread), "the thread stays open")
  local above = vim.api.nvim_win_get_config(thread)
  h.eq(above.row + above.height + 2, vim.api.nvim_win_get_config(reply).row, "the box is under the thread")
  write("Because.", "<C-s>")
  h.wait(function()
    return #h.gr(dir, { "thread", "1" }).comments == 2
  end, "replied")

  -- Its resolve button, clicked, resolves it.
  thread = wait_float("thread again")
  for id, label in vim.wo[thread].winbar:gmatch("%%(%d+)@v:lua%.GrButtonClick@%%#GrButton# (.-) %%#GrButtonKey#") do
    if label == "resolve" then
      _G.GrButtonClick(tonumber(id))
    end
  end
  h.wait(function()
    return h.gr(dir, { "thread", "1" }).state == "resolved"
  end, "resolved")
end

T["a reply box opens before running gr, when the repository is loaded"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Why?" })
  h.await(function(cb)
    require("gr").refresh(dir, cb)
  end)
  local cli = require("gr.cli")
  local gr, calls = cli.gr, {}
  cli.gr = function(root, args, opts, cb)
    table.insert(calls, args[1])
    return gr(root, args, opts, cb)
  end
  local ok, err = pcall(function()
    require("gr").reply_box("1")
    -- Open in this same turn of the loop; at most a reload started, not waited on.
    h.eq(true, float() ~= nil)
    h.eq(true, #calls <= 1 and (calls[1] == nil or calls[1] == "change"), vim.inspect(calls))
  end)
  cli.gr = gr
  vim.cmd.stopinsert()
  if float() then
    vim.api.nvim_win_close(float(), true)
  end
  assert(ok, err)
end

T["a new comment on lines with a thread opens under its comments"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  local src = vim.api.nvim_get_current_win()
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Why?" })
  require("gr").refresh(dir, function() end)
  h.wait(function()
    return #render.rows(buf) == 1
  end, "drawn")
  vim.cmd.redraw()
  vim.cmd("3Gr comment")
  local win = wait_float("comment box")
  local below = vim.fn.screenpos(src, 3, 1).row + #h.virt_lines(buf)
  h.eq(below, vim.api.nvim_win_get_config(win).row)
  vim.cmd.stopinsert()
  vim.api.nvim_win_close(win, true)
end

T["a reply from the buffer opens under the thread's comments"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  local src = vim.api.nvim_get_current_win()
  h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Why?" })
  require("gr").refresh(dir, function() end)
  h.wait(function()
    return #render.rows(buf) == 1
  end, "drawn")
  vim.cmd.redraw()
  require("gr").reply_box("1")
  local win = wait_float("reply box")
  -- Line 3's comments are its virtual lines; the box's border goes on the row after them, the
  -- editor's row below counted from 0.
  local below = vim.fn.screenpos(src, 3, 1).row + #h.virt_lines(buf)
  local info = vim.fn.getwininfo(src)[1]
  local config = vim.api.nvim_win_get_config(win)
  h.eq({ below, info.wincol - 1 + info.textoff }, { config.row, config.col })
end

return T
