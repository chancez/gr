-- Floating windows: a box to write a comment in, and a thread.
local config = require("gr.config")

local M = {}

--- The rows text takes in a window width columns wide, wrapping at word boundaries.
local function wrapped_height(text, width)
  local rows = 0
  for _, line in ipairs(text) do
    rows = rows + #require("gr.render").wrap(line, width)
  end
  return rows
end

--- Where a float height rows tall goes under lines first to last of window win, or above them
--- when there is no room under, as an editor-relative row and col; nil when neither fits.
local function beside_lines(anchor, height)
  local win = anchor.win
  local info = vim.fn.getwininfo(win)[1]
  local first = vim.fn.screenpos(win, anchor.first, 1).row
  local last = vim.fn.screenpos(win, anchor.last, 1).row
  if first == 0 or last == 0 then
    return nil
  end
  local col = info.wincol - 1 + info.textoff
  local rows = height + 2 -- and its border
  -- Rows the editor has for floats, above the command line.
  local bottom = vim.o.lines - vim.o.cmdheight - 1
  if last + rows <= bottom then
    return last, col
  end
  if first - 1 - rows >= 0 then
    return first - 1 - rows, col
  end
end

--- Opens a float on buf, as tall as text wrapped in it and at least min_height, within the screen.
--- With anchor { win, first, last }, it goes beside those lines of that window, scrolling it if
--- they are where nothing fits; with anchor { under }, under that float, moving it up or shrinking
--- it to make room; with anchor { at = { row, col, width } }, there; else in the middle of the
--- editor.
local function open_float(buf, title, text, min_height, anchor)
  local o = config.options.float
  local width = math.min(o.width, vim.o.columns - 4)
  -- One more for the winbar of buttons every float has.
  local height = math.max(math.min(wrapped_height(text, width), vim.o.lines - 7), min_height or 3) + 1
  local row, col
  if anchor and anchor.at then
    -- Where it was worked out to go, as under a thread's comments.
    row, col, width = anchor.at.row, anchor.at.col, anchor.at.width
    height = math.min(height, 10)
  elseif anchor and anchor.under and vim.api.nvim_win_is_valid(anchor.under) then
    -- Under another float, as wide, shrinking it to make room.
    local above = vim.api.nvim_win_get_config(anchor.under)
    local bottom = vim.o.lines - vim.o.cmdheight - 1
    -- Both, and their borders.
    local need = above.height + 2 + height + 2
    if above.row + need > bottom then
      above.row = math.max(bottom - need, 0)
      above.height = math.max(above.height - math.max(need - bottom, 0), 3)
      vim.api.nvim_win_set_config(
        anchor.under,
        { relative = "editor", row = above.row, col = above.col, height = above.height }
      )
      -- Its newest comments, nearest the reply.
      vim.api.nvim_win_call(anchor.under, function()
        vim.cmd("normal! G")
      end)
    end
    row, col, width = above.row + above.height + 2, above.col, above.width
  elseif anchor and anchor.win and vim.api.nvim_win_is_valid(anchor.win) then
    row, col = beside_lines(anchor, height)
    if not row then
      -- Bring the lines to the top of their window, and the float under them.
      vim.api.nvim_win_call(anchor.win, function()
        vim.api.nvim_win_set_cursor(anchor.win, { anchor.first, 0 })
        vim.cmd("normal! zt")
      end)
      row, col = beside_lines(anchor, height)
    end
    if col then
      width = math.min(width, vim.o.columns - col - 2)
    end
  end
  if not row then
    row = math.floor((vim.o.lines - height) / 2) - 1
    col = math.floor((vim.o.columns - width) / 2)
  end
  return vim.api.nvim_open_win(buf, true, {
    relative = "editor",
    row = row,
    col = col,
    width = width,
    height = height,
    style = "minimal",
    border = o.border,
    title = " " .. title .. " ",
    title_pos = "left",
  })
end

local function scratch(ft)
  local buf = vim.api.nvim_create_buf(false, true)
  vim.bo[buf].bufhidden = "wipe"
  vim.bo[buf].filetype = ft
  return buf
end

-- Unsent comments, by what they are on, kept when their box closes some way other than q or <Esc>
-- or sending, as by :q, to be there when it opens again.
local unsent = {}

local highlight_ns = vim.api.nvim_create_namespace("gr.compose")

-- Callbacks of the buttons drawn in floats' winbars, by the number their click regions carry.
local buttons = {}
local next_button = 0

--- Statusline click regions call a global function by name, with the region's number.
function _G.GrButtonClick(id)
  local fn = buttons[id]
  if fn then
    vim.schedule(fn)
  end
end

--- A winbar of buttons, each { label, fn, icon?, key? }, that a click runs, drawn as the TUI's:
--- icon, label, and the key that does the same, muted.
local function button_bar(list)
  local parts = {}
  for _, b in ipairs(list) do
    next_button = next_button + 1
    buttons[next_button] = b[2]
    local text = config.button(b[1], b[3]):gsub("%%", "%%%%")
    local key = b[4] and ("%#GrButtonKey#" .. b[4]:gsub("%%", "%%%%") .. " ") or ""
    table.insert(parts, "%" .. next_button .. "@v:lua.GrButtonClick@%#GrButton#" .. text .. key .. "%*%X")
  end
  return " " .. table.concat(parts, " ")
end

--- Opens a box to write a comment in. <C-s> calls on_submit(body), and with publish set, <M-s>
--- calls on_submit(body, true). q or <Esc> in normal mode closes it, asking first when it holds
--- something. With anchor, { win, buf, first, last }, the box opens beside those lines and they
--- are highlighted while it is open. key names what the comment is on, to keep it if the box
--- closes otherwise.
--- body is the comment being edited; text is unsent text to start with.
--- on_close(submitted) runs once it has closed.
---@param opts { title: string, body?: string, text?: string, on_close?: fun(submitted: boolean), publish?: boolean, submit_label?: string, allow_empty?: boolean, anchor?: table, key?: string, on_submit: fun(body: string, publish?: boolean) }
function M.compose(opts)
  local buf = scratch("markdown")
  local body = opts.body or opts.text or (opts.key and unsent[opts.key])
  if body then
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, vim.split(body, "\n", { plain = true }))
  end
  local anchor = opts.anchor
  local win = open_float(buf, opts.title, vim.split(body or "", "\n"), 10, anchor)
  vim.wo[win].wrap = true
  vim.wo[win].linebreak = true
  if anchor and anchor.first then
    vim.api.nvim_buf_set_extmark(anchor.buf, highlight_ns, anchor.first - 1, 0, {
      end_row = anchor.last - 1,
      line_hl_group = "GrComposing",
      priority = 200,
    })
  end

  local function text()
    return vim.trim(table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), "\n"))
  end
  -- sent is set once the box closes on purpose, submitted or cancelled; submitted, when sent.
  local sent, submitted = false, false
  vim.api.nvim_create_autocmd("WinClosed", {
    pattern = tostring(win),
    once = true,
    callback = function()
      if anchor and anchor.buf and vim.api.nvim_buf_is_valid(anchor.buf) then
        vim.api.nvim_buf_clear_namespace(anchor.buf, highlight_ns, 0, -1)
      end
      if opts.key and not sent and vim.api.nvim_buf_is_valid(buf) then
        local t = text()
        unsent[opts.key] = t ~= "" and t or nil
      end
      if opts.on_close then
        vim.schedule(function()
          opts.on_close(submitted)
        end)
      end
    end,
  })
  local function close()
    vim.api.nvim_win_close(win, true)
  end
  local function submit(publish)
    local t = text()
    if t == "" and not opts.allow_empty then
      return vim.notify("gr: the comment is empty", vim.log.levels.WARN)
    end
    sent, submitted = true, true
    if opts.key then
      unsent[opts.key] = nil
    end
    vim.cmd.stopinsert()
    close()
    opts.on_submit(t, publish)
  end
  local function cancel()
    local t = text()
    if t ~= "" and t ~= vim.trim(opts.body or "") then
      if vim.fn.confirm("Discard this comment?", "&Discard\n&Keep editing", 2) ~= 1 then
        return
      end
    end
    sent = true
    if opts.key then
      unsent[opts.key] = nil
    end
    close()
  end
  local map = function(modes, lhs, fn)
    vim.keymap.set(modes, lhs, fn, { buffer = buf, nowait = true })
  end
  map({ "n", "i" }, "<C-s>", function()
    submit(false)
  end)
  if opts.publish then
    map({ "n", "i" }, "<M-s>", function()
      submit(true)
    end)
  end
  map("n", "q", cancel)
  map("n", "<Esc>", cancel)
  local bar = {
    {
      opts.submit_label or "add to review",
      function()
        submit(false)
      end,
      "save",
      "<C-s>",
    },
  }
  if opts.publish then
    table.insert(bar, {
      "comment now",
      function()
        submit(true)
      end,
      "publish",
      "<M-s>",
    })
  end
  table.insert(bar, { "cancel", cancel, "cancel", "q" })
  vim.wo[win].winbar = button_bar(bar)
  if body then
    -- At the end of what is there, a comment being edited or left unsent, to go on writing.
    vim.api.nvim_win_set_cursor(win, { vim.api.nvim_buf_line_count(buf), 0 })
    vim.cmd.startinsert({ bang = true })
  else
    vim.cmd.startinsert()
  end
  return buf, win
end

local function location_text(t)
  local loc = t.location
  local where = loc.path or "the change"
  if loc.scope == "commit" then
    where = (loc.path or "") .. " in " .. loc.commit:sub(1, 8)
  end
  if loc.start_line then
    where = where .. ":" .. loc.start_line
    if loc.end_line and loc.end_line ~= loc.start_line then
      where = where .. "-" .. loc.end_line
    end
  end
  return where
end

--- Lines showing a thread, and the comment each line belongs to.
local thread_ns = vim.api.nvim_create_namespace("gr.thread")

--- A thread as lines for a float, drawn as its comments are inline: a header in its state's
--- color, then each comment's author and time, and its text indented under them. opts.mine(c)
--- says whether comment c is the author's, whose lines get opts.buttons, each { label, action }.
--- Returns the lines, the comment each line belongs to, highlights { line, from, to, hl } (0-based,
--- by byte), and buttons { line, from, to, action, comment }.
function M.thread_lines(t, opts)
  opts = opts or {}
  local render = require("gr.render")
  local out, owners, hls, spans = {}, {}, {}, {}
  -- Adds a line of parts, each { text, hl?, action? }, for comment c.
  local function add(parts, c)
    local line = ""
    for _, p in ipairs(parts) do
      if p[2] then
        table.insert(hls, { #out, #line, #line + #p[1], p[2] })
      end
      if p[3] then
        table.insert(spans, { #out, #line, #line + #p[1], p[3], c })
      end
      line = line .. p[1]
    end
    table.insert(out, line)
    owners[#out] = c
  end
  local hl = render.state_hl(t)
  local draft = t.draft or (t.comments[1] and t.comments[1].draft)
  local glyph = config.glyphs()[draft and "draft" or t.state] or ""
  local header = { { glyph .. " #" .. t.ref .. " " .. t.state, hl } }
  if draft then
    table.insert(header, { " draft", "GrDraft" })
  end
  if t.outdated then
    table.insert(header, { " outdated", "GrOutdated" })
  end
  add(header)
  add({ { location_text(t), "GrMuted" } })
  local code = t.location.lines or {}
  if #code > 0 then
    -- The lines it is on, highlighted as their file is.
    local ft = t.location.path and vim.filetype.match({ filename = t.location.path }) or ""
    add({ { "```" .. ft } })
    for _, l in ipairs(code) do
      add({ { l } })
    end
    add({ { "```" } })
  end
  for _, c in ipairs(t.comments) do
    add({ { "" } })
    local when = c.created_at:sub(1, 16):gsub("T", " ")
    local parts = { { c.author.name, "GrAuthor" }, { "  " .. when .. (c.draft and " (draft)" or ""), "GrMuted" } }
    if opts.mine and opts.mine(c) then
      for _, b in ipairs(opts.buttons or {}) do
        table.insert(parts, { "  " })
        table.insert(parts, { config.button(b[1], b[1]), "GrButton", b[2] })
      end
    end
    add(parts, c)
    for _, l in ipairs(vim.split(vim.trim((c.body:gsub("\r", ""))), "\n", { plain = true })) do
      add({ { "  " .. l } }, c)
    end
  end
  return out, owners, hls, spans
end

--- Draws highlights from thread_lines in buf.
function M.decorate(buf, hls)
  vim.api.nvim_buf_clear_namespace(buf, thread_ns, 0, -1)
  for _, h in ipairs(hls) do
    vim.api.nvim_buf_set_extmark(buf, thread_ns, h[1], h[2], { end_col = h[3], hl_group = h[4], priority = 150 })
  end
end

-- The buttons of open thread floats, by buffer: thread_lines' spans, and the functions they run.
local float_buttons = {}

--- The button of a thread float a getmousepos() is on: { span, run }, or nil.
local function button_at(pos)
  if not pos.winid or pos.winid == 0 or not vim.api.nvim_win_is_valid(pos.winid) then
    return nil
  end
  local f = float_buttons[vim.api.nvim_win_get_buf(pos.winid)]
  if not f then
    return nil
  end
  for _, span in ipairs(f.spans) do
    if span[1] == pos.line - 1 and pos.column - 1 >= span[2] and pos.column - 1 < span[3] then
      return span, f
    end
  end
end

--- Runs the thread float button a click landed on, flashing it first. Returns whether it did.
function M.click(pos)
  local span, f = button_at(pos)
  if not span then
    return false
  end
  local mark = vim.api.nvim_buf_set_extmark(f.buf, thread_ns, span[1], span[2], {
    end_col = span[3],
    hl_group = "GrButtonActive",
    priority = 200,
  })
  vim.cmd.redraw()
  vim.defer_fn(function()
    pcall(vim.api.nvim_buf_del_extmark, f.buf, thread_ns, mark)
    f.run(span[4], span[5])
  end, 120)
  return true
end

local hover_mark

--- Lights the thread float button the mouse is over.
function M.hover(pos)
  if hover_mark then
    pcall(vim.api.nvim_buf_del_extmark, hover_mark[1], thread_ns, hover_mark[2])
    hover_mark = nil
  end
  local span, f = button_at(pos)
  if span then
    hover_mark = {
      f.buf,
      vim.api.nvim_buf_set_extmark(f.buf, thread_ns, span[1], span[2], {
        end_col = span[3],
        hl_group = "GrButtonHover",
        priority = 190,
      }),
    }
  end
end

--- Shows thread t in a float, with buttons in its winbar and keys for actions, each { key, desc,
--- fn(comment, float) }: comment is the one under the cursor, and float { win, close }. The float
--- closes before fn runs unless the action has keep set. opts.comment_actions, the same, act on a
--- comment: by key on the one under the cursor, and as buttons on each comment opts.mine(c) says is
--- the author's.
---@param actions { key: string, desc: string, keep?: boolean, fn: fun(comment?: table, float: table) }[]
function M.thread(t, actions, opts)
  opts = opts or {}
  local buf = scratch("markdown")
  local comment_actions = opts.comment_actions or {}
  local buttons = vim.tbl_map(function(a)
    return { a.desc, a.key }
  end, comment_actions)
  local text, owners, hls, spans = M.thread_lines(t, { mine = opts.mine, buttons = buttons })
  vim.api.nvim_buf_set_lines(buf, 0, -1, false, text)
  vim.bo[buf].modifiable = false
  M.decorate(buf, hls)
  local win = open_float(buf, "gr thread #" .. t.ref, text)
  vim.wo[win].wrap = true
  vim.wo[win].linebreak = true
  -- A comment's wrapped lines keep its indent.
  vim.wo[win].breakindent = true
  vim.wo[win].conceallevel = 2
  local function close()
    if vim.api.nvim_win_is_valid(win) then
      vim.api.nvim_win_close(win, true)
    end
  end
  local float = { win = win, close = close }
  local function runner(a, comment)
    return function()
      if comment == nil and vim.api.nvim_win_is_valid(win) then
        comment = owners[vim.api.nvim_win_get_cursor(win)[1]]
      end
      if not a.keep then
        close()
      end
      a.fn(comment or nil, float)
    end
  end
  local bar = {}
  for _, a in ipairs(actions) do
    vim.keymap.set("n", a.key, runner(a), { buffer = buf, nowait = true, desc = a.desc })
    table.insert(bar, { a.desc, runner(a), a.icon or a.desc, a.key })
  end
  local by_key = {}
  for _, a in ipairs(comment_actions) do
    by_key[a.key] = a
    vim.keymap.set("n", a.key, runner(a), { buffer = buf, nowait = true, desc = a.desc })
  end
  float_buttons[buf] = {
    buf = buf,
    spans = spans,
    run = function(key, comment)
      runner(by_key[key], comment)()
    end,
  }
  vim.api.nvim_create_autocmd("BufWipeout", {
    buffer = buf,
    once = true,
    callback = function()
      float_buttons[buf] = nil
    end,
  })
  table.insert(bar, { "close", close, "close", "q" })
  vim.wo[win].winbar = button_bar(bar)
  vim.keymap.set("n", "q", close, { buffer = buf, nowait = true })
  vim.keymap.set("n", "<Esc>", close, { buffer = buf, nowait = true })
  return buf, win
end

return M
