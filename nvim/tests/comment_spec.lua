local h = require("helpers")
local gr = require("gr")
local config = require("gr.config")
local render = require("gr.render")
local repo = require("gr.repo")

local T = {}

--- Comments on lines first to last of the current buffer, as :Gr comment and <C-s> do.
local function comment(first, last, body, publish)
  local err, target = h.await(function(cb)
    gr.locate_lines(0, first, last, cb)
  end)
  if err then
    return err
  end
  return h.await(function(cb)
    gr.post(target, body, publish, cb)
  end)
end

local function drawn(buf, n)
  h.wait(function()
    return #render.rows(buf) == n
  end, n .. " threads drawn")
end

T["comments on a line and draws the draft under it"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  local err, t = comment(3, 3, "Why upper case?\nIt shouts.")
  h.eq(nil, err)
  h.eq(
    { ref = "1", draft = true, path = "a.txt", lines = { "THREE" } },
    { ref = t.ref, draft = t.draft, path = t.location.path, lines = t.location.lines }
  )
  drawn(buf, 1)
  h.eq({
    "3: v * #1 open draft",
    "3: | Tester  DATE (draft)",
    "3: |   Why upper case?",
    "3: |   It shouts.",
  }, h.virt_lines(buf))
  h.eq({ { ref = "1", first = 3, last = 3 } }, render.at(buf, 3))
end

T["maps buffer lines onto the committed file"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  -- Two lines not yet committed above the change move it to line 5.
  vim.api.nvim_buf_set_lines(buf, 0, 0, false, { "draft 1", "draft 2" })
  h.eq(nil, (comment(5, 5, "Here.")))
  local threads = h.gr(dir, { "threads" })
  h.eq({ 3, 3 }, { threads[1].location.start_line, threads[1].location.end_line })
  drawn(buf, 1)
  h.eq({ { ref = "1", first = 5, last = 5 } }, render.at(buf, 5))

  h.eq("lines 1-1 have changes that are not committed", (comment(1, 1, "Nope.")))
end

T["refuses lines outside the change's diff"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  -- The hunk is lines 1-6, three of context around line 3. With no change yet, gr says so.
  h.eq("lines 8-8 of a.txt are not in the diff", (comment(8, 8, "Far away.")))
  -- With one, the plugin does, before a comment is written.
  h.eq(nil, (comment(3, 3, "Here.")))
  h.eq("lines 8-8 of a.txt are not in change #1's diff", (comment(8, 8, "Far away.")))
end

T["toggling hides the comments and keeps the signs"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  comment(3, 3, "Hm.")
  drawn(buf, 1)
  gr.toggle(false)
  drawn(buf, 1)
  h.eq({}, h.virt_lines(buf))
  gr.toggle(true)
  h.wait(function()
    return #h.virt_lines(buf) > 0
  end, "virtual lines")
  config.options.inline = true
end

T["replies and resolves, and resolved threads go"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/b.txt")
  local buf = vim.api.nvim_get_current_buf()
  comment(1, 1, "New file?", true)
  drawn(buf, 1)
  h.eq(
    nil,
    h.await(function(cb)
      gr.reply(dir, "1", "Yes.", cb)
    end)
  )
  h.wait(function()
    return #h.virt_lines(buf) == 5
  end, "reply drawn")
  h.eq(
    { "1: v o #1 open", "1: | Tester  DATE", "1: |   New file?", "1: | Tester  DATE", "1: |   Yes." },
    h.virt_lines(buf)
  )
  h.eq(
    nil,
    h.await(function(cb)
      gr.set_state(dir, "1", "resolve", cb)
    end)
  )
  drawn(buf, 0)
  h.eq("resolved", h.gr(dir, { "thread", "1" }).state)
  -- :Gr show goes through all, resolved, and unresolved threads.
  local seen = {}
  for _ = 1, 3 do
    vim.cmd("Gr show")
    drawn(buf, config.options.show == "unresolved" and 0 or 1)
    table.insert(seen, config.options.show)
  end
  h.eq({ "all", "resolved", "unresolved" }, seen)
  vim.cmd("Gr show open")
  drawn(buf, 0)
  config.options.show = "unresolved"
end

T["finds no change on a branch without one, and makes none"] = function()
  local dir = h.repo()
  h.run(dir, { "git", "checkout", "-q", "main" })
  vim.cmd.edit(dir .. "/a.txt")
  local err, r = h.await(function(cb)
    repo.load(dir, { force = true }, cb)
  end)
  h.eq({ nil, nil, {} }, { err, r.change, r.threads })
  h.eq({}, h.gr(dir, { "change", "list" }))
end

T["long comments wrap to the window, and the line under them finds their thread"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  vim.cmd("60vsplit")
  local long = string.rep("one two three four five six seven eight nine ten ", 3)
  comment(3, 3, long)
  drawn(buf, 1)
  local info = vim.fn.getwininfo(vim.api.nvim_get_current_win())[1]
  -- The text is 60 columns less the sign and number columns, and one spare.
  local width = 60 - info.textoff - 1 - #"| " - #"  "
  local want = { "3: v * #1 open draft", "3: | Tester  DATE (draft)" }
  for _, l in ipairs(render.wrap(long, width)) do
    table.insert(want, "3: |   " .. l)
  end
  h.eq(want, h.virt_lines(buf))
  assert(#want > 3, "it wrapped")

  gr.wrap(false)
  h.wait(function()
    return #h.virt_lines(buf) == 3
  end, "unwrapped")
  config.options.wrap = true

  local hls = {}
  for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, render.ns, { 2, 0 }, { 2, -1 }, { details = true })) do
    if m[4].number_hl_group then
      table.insert(hls, m[4].number_hl_group)
    end
  end
  h.eq({ "GrDraft" }, hls)
  for row, want_ref in pairs({ [2] = false, [3] = "1", [4] = "1", [5] = false }) do
    vim.api.nvim_win_set_cursor(0, { row, 0 })
    h.eq(want_ref or nil, gr.thread_at_cursor(), "thread at line " .. row)
  end
end

T["a thread over several lines is bracketed in the sign column"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  comment(2, 4, "These three.")
  drawn(buf, 1)
  local signs = {}
  for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, render.ns, 0, -1, { details = true })) do
    if m[4].sign_text then
      table.insert(signs, { m[2] + 1, vim.trim(m[4].sign_text) })
    end
  end
  table.sort(signs, function(a, b)
    return a[1] < b[1]
  end)
  h.eq({ { 2, "*" }, { 3, "|" }, { 4, "`" } }, signs)
end

T[":Gr next and :Gr prev go from thread to thread"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  comment(2, 2, "a")
  comment(5, 5, "b")
  drawn(buf, 2)
  vim.api.nvim_win_set_cursor(0, { 1, 0 })
  local seen = {}
  for _, cmd in ipairs({ "next", "next", "next", "prev", "prev" }) do
    vim.cmd("Gr " .. cmd)
    table.insert(seen, vim.api.nvim_win_get_cursor(0)[1])
  end
  h.eq({ 2, 5, 5, 2, 2 }, seen)
end

T[":Gr next lands on the line a thread's comments hang from, and shows them"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  vim.cmd("resize 8")
  comment(2, 4, "Three lines.")
  drawn(buf, 1)
  vim.api.nvim_win_set_cursor(0, { 1, 0 })
  vim.cmd("Gr next")
  h.eq(4, vim.api.nvim_win_get_cursor(0)[1])
  -- Its lines and its comments' three, all in view.
  local win = vim.api.nvim_get_current_win()
  local top = vim.fn.win_screenpos(win)[1]
  local comments_end = vim.fn.screenpos(win, 4, 1).row + #h.virt_lines(buf)
  h.eq(
    true,
    vim.fn.screenpos(win, 2, 1).row >= top and comments_end <= top + vim.api.nvim_win_get_height(win),
    "in view"
  )
end

T["a box sets threads apart: one background, as wide as the widest line, a line under it"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  config.options.box, config.options.border, config.options.wrap = true, false, false
  local ok, err = pcall(function()
    comment(3, 3, "Why?\r\nIt was lower.")
    drawn(buf, 1)
    h.wait(function()
      return #h.virt_lines(buf) == 5
    end, "the box")
    local lines = {}
    for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, render.ns, 0, -1, { details = true })) do
      for _, l in ipairs(m[4].virt_lines or {}) do
        local text, bg = "", true
        for i, chunk in ipairs(l) do
          text = text .. chunk[1]
          -- Past the indent, every chunk is on GrThread.
          if i > 1 then
            local hl = chunk[2]
            bg = bg and (hl == "GrThread" or (type(hl) == "table" and hl[#hl] == "GrThread"))
          end
        end
        table.insert(lines, { text, bg })
      end
    end
    -- The widest line and a column of margin.
    local when = h.gr(dir, { "thread", "1" }).comments[1].created_at:sub(1, 16):gsub("T", " ")
    local author = "| Tester  " .. when .. " (draft)"
    local width = #author + 1
    local function boxed(s)
      return { s .. string.rep(" ", width - #s), true }
    end
    h.eq({
      boxed("v * #1 open draft"),
      boxed(author),
      boxed("|   Why?"),
      boxed("|   It was lower."),
      { "", true },
    }, lines)
  end)
  config.options.box, config.options.border, config.options.wrap = false, true, true
  assert(ok, err)
end

T["a border goes around the comments, with the thread's buttons in its bottom edge"] = function()
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  config.options.box, config.options.buttons, config.options.wrap = true, true, false
  local ok, err = pcall(function()
    comment(3, 3, "Use `upper` here.")
    drawn(buf, 1)
    h.wait(function()
      return #h.virt_lines(buf) == 6
    end, "the border")
    local lines = vim.tbl_map(function(l)
      return (l:gsub("%s+$", ""))
    end, h.virt_lines(buf, true))
    local when = h.gr(dir, { "thread", "1" }).comments[1].created_at:sub(1, 16):gsub("T", " ")
    local author = "Tester  " .. when .. " (draft)  copy   edit   delete "
    -- The widest line and a column of margin, inside the edges.
    local inner = #author + 1
    local function row(text)
      return "3: | " .. text .. string.rep(" ", inner - #text) .. " |"
    end
    local edge = string.rep("-", inner + 2)
    local buttons = "- reply - resolve - address -"
    -- The ASCII glyphs, as the specs draw with. Backquotes go, and the code in them is GrCode.
    h.eq({
      "3: v * #1 open draft  open",
      "3: +" .. edge .. "+",
      row(author),
      row("  Use upper here."),
      "3: +" .. buttons .. string.rep("-", inner + 2 - #buttons) .. "+",
      "3:",
    }, lines)
    local code
    for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, render.ns, 0, -1, { details = true })) do
      for _, l in ipairs(m[4].virt_lines or {}) do
        for _, chunk in ipairs(l) do
          if chunk[1] == "upper" then
            code = chunk[2][1]
          end
        end
      end
    end
    h.eq("GrCode", code)
  end)
  config.options.box, config.options.buttons, config.options.wrap = false, false, true
  assert(ok, err)
end

T["a box is no wider than box_width, however wide the window"] = function()
  vim.o.columns = 200
  local dir = h.repo()
  vim.cmd.edit(dir .. "/a.txt")
  local buf = vim.api.nvim_get_current_buf()
  config.options.box, config.options.box_width = true, 60
  local ok, err = pcall(function()
    comment(3, 3, string.rep("word ", 40))
    drawn(buf, 1)
    h.wait(function()
      return #h.virt_lines(buf) > 4
    end, "the box")
    local widest = 0
    for _, l in ipairs(h.virt_lines(buf, true)) do
      widest = math.max(widest, vim.fn.strdisplaywidth(l:sub(#"3: " + 1)))
    end
    h.eq(60, widest)
  end)
  config.options.box, config.options.box_width, vim.o.columns = false, 100, 80
  assert(ok, err)
end

T["wrap breaks at spaces and cuts words longer than a line"] = function()
  h.eq({ "aaa bb", "cccccc", "ccc d" }, render.wrap("aaa bb ccccccccc d", 6))
  h.eq({ "short" }, render.wrap("short", 6))
end

return T
