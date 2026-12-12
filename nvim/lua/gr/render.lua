-- Drawing threads in the buffers of the files they are on: a sign on their lines, and with inline
-- on, the comments as virtual lines under them.
local cli = require("gr.cli")
local config = require("gr.config")
local lines = require("gr.lines")
local repo = require("gr.repo")
local where = require("gr.where")

local M = {}

M.ns = vim.api.nvim_create_namespace("gr")

--- Thread refs by buffer and the id of the extmark over the thread's lines.
---@type table<integer, table<integer, string>>
M.placed = {}

--- What clicks on a buffer's virtual lines do, by the row (0-based) they are on: for each thread
--- drawn there, its ref, whether they are above the row, and thread_lines' actions.
M.clicks = {}

-- A buffer's latest render, so an older one finishing late draws nothing.
local generation = {}

local highlights = {
  GrOpen = "DiagnosticWarn",
  GrAddressed = "DiagnosticInfo",
  GrResolved = "DiagnosticOk",
  GrDraft = "DiagnosticHint",
  GrOutdated = "Comment",
  GrAuthor = "Title",
  GrBody = "Normal",
  GrMuted = "Comment",
  GrComposing = "Visual",
  GrButton = "Pmenu",
  GrButtonHover = "PmenuSel",
  GrButtonKey = "PmenuExtra",
  GrCode = "String",
  GrButtonActive = "IncSearch",
  GrThread = "CursorLine",
}

function M.setup_highlights()
  for group, link in pairs(highlights) do
    vim.api.nvim_set_hl(0, group, { link = link, default = true })
  end
end

local state_hl = { open = "GrOpen", addressed = "GrAddressed", resolved = "GrResolved" }

local function is_draft(t)
  return t.draft or (t.comments[1] and t.comments[1].draft)
end

function M.state_hl(t)
  if is_draft(t) then
    return "GrDraft"
  end
  return state_hl[t.state] or "GrOpen"
end

--- Whether a thread is drawn in buffer w. A file's buffer shows its threads on either side; a diff
--- view's side shows those on it, and a commit's view those on the commit.
---@param w gr.Where
local function shown(t, w)
  local loc = t.location
  if t.summary or loc.scope == "change" or loc.path ~= w.path then
    return false
  end
  local keep = repo.filter()
  if keep and not keep(t) then
    return false
  end
  if t.outdated and not config.options.show_outdated then
    return false
  end
  if w.session then
    if loc.side ~= w.side then
      return false
    end
    if w.commit and (loc.scope ~= "commit" or loc.commit ~= w.commit) then
      return false
    end
  end
  return true
end

--- The commit-ish whose content a thread's line numbers count in.
local function source(r, t)
  local loc = t.location
  if loc.scope == "commit" then
    return loc.side == "old" and loc.commit .. "^" or loc.commit
  end
  local rev = repo.revision(r, loc.revision)
  if rev then
    return loc.side == "old" and rev.base or rev.head
  end
end

-- The narrowest a comment wraps to: narrower reads worse than running off a small window.
local min_wrap = 30

--- Splits text into lines of at most width display cells, at spaces where it can.
function M.wrap(text, width)
  if not width or width < 1 or vim.fn.strdisplaywidth(text) <= width then
    return { text }
  end
  local out, line = {}, ""
  for word in text:gmatch("%S+") do
    local candidate = line == "" and word or (line .. " " .. word)
    if vim.fn.strdisplaywidth(candidate) <= width then
      line = candidate
    else
      if line ~= "" then
        table.insert(out, line)
      end
      -- A word longer than a line is cut.
      while vim.fn.strdisplaywidth(word) > width do
        local cut = vim.fn.strcharpart(word, 0, width)
        table.insert(out, cut)
        word = vim.fn.strcharpart(word, vim.fn.strchars(cut))
      end
      line = word
    end
  end
  if line ~= "" then
    table.insert(out, line)
  end
  return out
end

--- How a thread is drawn, by repository and ref: "folded" for its header alone, "expanded" for every
--- line of its comments; else up to max_lines of each.
---@type table<string, "folded"|"expanded">
M.views = {}

local function view_key(root, ref)
  return root .. "\0" .. ref
end

function M.view(root, ref)
  return M.views[view_key(root, ref)]
end

--- Folds or unfolds a thread, or expands or shortens it: what is "folded" or "expanded".
function M.toggle_view(root, ref, what)
  local key = view_key(root, ref)
  M.views[key] = M.views[key] ~= what and what or nil
  M.repo(root)
end

--- Splits a comment's line into words, each a list of pieces { text, hl }: text in backquotes is
--- code, drawn without them as GrCode, the rest GrBody. An unmatched backquote is kept.
local function words(text)
  local segments = vim.split(text, "`", { plain = true })
  if #segments % 2 == 0 then
    local last = table.remove(segments)
    segments[#segments] = segments[#segments] .. "`" .. last
  end
  local out, cur = {}, {}
  for i, seg in ipairs(segments) do
    local hl = i % 2 == 0 and "GrCode" or "GrBody"
    for space, word in seg:gmatch("(%s*)(%S*)") do
      if space ~= "" and #cur > 0 then
        table.insert(out, cur)
        cur = {}
      end
      if word ~= "" then
        table.insert(cur, { word, hl })
      end
    end
  end
  if #cur > 0 then
    table.insert(out, cur)
  end
  return out
end

--- Wraps a comment's line to width display cells, as wrap does, keeping its code highlighted: lines
--- of pieces { text, hl }.
function M.rich_wrap(text, width)
  local lines, line, w = {}, {}, 0
  for _, word in ipairs(words(text)) do
    local ww = 0
    for _, p in ipairs(word) do
      ww = ww + vim.fn.strdisplaywidth(p[1])
    end
    if #line > 0 and width and w + 1 + ww > width then
      table.insert(lines, line)
      line, w = {}, 0
    end
    if #line > 0 then
      table.insert(line, { " ", "GrBody" })
      w = w + 1
    end
    vim.list_extend(line, word)
    w = w + ww
  end
  table.insert(lines, line)
  return lines
end

--- The virtual lines drawing a thread, indented by indent columns, in a buffer of side, as view
--- says. With width, comments wrap to fit in it. Also returns what a click does on each line: by
--- line, a list of { first, last, action } for display columns, and default for the rest. Actions
--- are "fold", "expand", "open", "reply", "resolve", and "reopen". hot, { action, hl }, draws that
--- button in hl, as when the mouse is over it. me is the author's name, whose comments get buttons
--- to edit and delete them.
function M.thread_lines(t, indent, side, width, view, hot, me)
  local pad = string.rep(" ", indent)
  local hl = M.state_hl(t)
  local glyph = config.glyphs()[is_draft(t) and "draft" or t.state] or ""
  local out, actions = {}, {}
  -- Adds a line of chunks, each { text, hl, action? }, after the indent.
  local function add(chunks, default, comment)
    local line, spans, col = { { pad, "" } }, {}, indent
    for _, c in ipairs(chunks) do
      local w = vim.fn.strdisplaywidth(c[1])
      table.insert(line, { c[1], c[2] })
      if c[3] then
        table.insert(spans, { col + 1, col + w, c[3] })
      end
      col = col + w
    end
    spans.default = default
    -- The comment the line is of, for a menu on it.
    spans.comment = comment
    table.insert(out, line)
    table.insert(actions, spans)
  end

  -- A chevron to click, as the TUI's folds have, then the state's symbol.
  local glyphs = config.glyphs()
  local chevron = view == "folded" and glyphs.folded or glyphs.unfolded
  local header = { { chevron, "GrMuted", "fold" }, { " " .. glyph .. " #" .. t.ref .. " " .. t.state, hl } }
  if is_draft(t) then
    table.insert(header, { " draft", "GrDraft" })
  end
  if t.outdated then
    table.insert(header, { " outdated", "GrOutdated" })
  end
  if t.location.side == "old" and side ~= "old" then
    table.insert(header, { " on removed lines", "GrMuted" })
  end
  if view == "folded" then
    table.insert(header, { " (" .. #t.comments .. (#t.comments == 1 and " comment)" or " comments)"), "GrMuted" })
  end
  if config.show_buttons() then
    -- In a bordered box, replying and resolving are on its bottom edge.
    local bordered = config.options.box and config.options.border and view ~= "folded"
    local list = bordered and { "open" } or { "reply", t.state == "resolved" and "reopen" or "resolve", "open" }
    for _, b in ipairs(list) do
      table.insert(header, { " ", "GrMuted" })
      table.insert(header, { config.button(b, b), hot and hot.action == b and hot.hl or "GrButton", b })
    end
  end
  add(header, "fold")

  if view ~= "folded" then
    local border = config.options.box and config.options.border
    local g = border and (glyphs.border or {}) or {}
    -- Pieces of a comment's lines, each { text, hl, action? }, before the edges are added.
    local rows = {}
    local function row(pieces, default, comment)
      table.insert(rows, { pieces = pieces, default = default, comment = comment })
    end
    -- What text has to wrap in: the box less its edges and the body's indent.
    local edges = border and 4 or 2
    local body_width = width and math.max(width - indent - edges - 2, min_wrap)
    local max = view == "expanded" and math.huge or config.options.max_lines
    for _, c in ipairs(t.comments) do
      local when = c.created_at:sub(1, 16):gsub("T", " ")
      local author = {
        { c.author.name, "GrAuthor" },
        { "  " .. when .. (c.draft and " (draft)" or ""), "GrMuted" },
      }
      -- Any comment can be copied, as its text cannot be selected here; the author's own can be
      -- edited and deleted too.
      if config.show_buttons() then
        local list = (me and c.author.name == me) and { "copy", "edit", "delete" } or { "copy" }
        for _, b in ipairs(list) do
          local action = b .. ":" .. c.id
          table.insert(author, { " ", "GrMuted" })
          table.insert(author, { config.button(b, b), hot and hot.action == action and hot.hl or "GrButton", action })
        end
      end
      row(author, nil, c.id)
      local body = {}
      -- Comments from elsewhere, as GitHub, may end their lines with \r\n.
      for _, l in ipairs(vim.split(vim.trim((c.body:gsub("\r", ""))), "\n", { plain = true })) do
        vim.list_extend(body, M.rich_wrap(l, body_width))
      end
      for i = 1, math.min(#body, max) do
        row(vim.list_extend({ { "  ", "GrBody" } }, body[i]), nil, c.id)
      end
      if #body > max then
        row({ { "  ... " .. (#body - max) .. " more lines", "GrMuted" } }, "expand", c.id)
      end
    end

    -- As wide as the window's text, or the widest line, past the indent.
    local function piece_width(pieces)
      local w = 0
      for _, p in ipairs(pieces) do
        w = w + vim.fn.strdisplaywidth(p[1])
      end
      return w
    end
    local widest = 0
    for _, r in ipairs(rows) do
      widest = math.max(widest, piece_width(r.pieces))
    end
    -- Wrapped, rows already leave room inside the bound; unwrapped, a column of margin.
    local inner = width and math.max(width - indent - edges, widest) or widest + 1

    local left = border and ((g.v or "|") .. " ") or "| "
    if border then
      add({ { (g.tl or "+") .. string.rep(g.h or "-", inner + 2) .. (g.tr or "+"), hl } })
    end
    for _, r in ipairs(rows) do
      local chunks = { { left, hl } }
      vim.list_extend(chunks, r.pieces)
      if border then
        table.insert(chunks, { string.rep(" ", inner - piece_width(r.pieces)), "GrBody" })
        table.insert(chunks, { " " .. (g.v or "|"), hl })
      end
      add(chunks, r.default, r.comment)
    end
    if border then
      -- The thread's buttons sit in its bottom edge, as the TUI's do.
      local bottom = { { (g.bl or "+") .. (g.h or "-"), hl } }
      local used = 1
      if config.show_buttons() then
        for _, b in ipairs({ "reply", t.state == "resolved" and "reopen" or "resolve", "address" }) do
          local text = config.button(b, b)
          table.insert(bottom, { text, hot and hot.action == b and hot.hl or "GrButton", b })
          table.insert(bottom, { g.h or "-", hl })
          used = used + vim.fn.strdisplaywidth(text) + 1
        end
      end
      table.insert(bottom, { string.rep(g.h or "-", math.max(inner + 2 - used, 0)) .. (g.br or "+"), hl })
      add(bottom)
    end
  end

  if config.options.box then
    M.box(out, indent, width, config.options.border and view ~= "folded")
    -- And a line apart from the code under it.
    table.insert(out, { { "", "" } })
    table.insert(actions, {})
  end
  return out, actions
end

--- Sets lines, each an indent's chunk then the thread's, on GrThread's background, as one block
--- as wide as width, or the widest line, past the indent.
function M.box(lines, indent, width, bordered)
  local widths, widest = {}, 0
  for i, line in ipairs(lines) do
    local w = 0
    for j = 2, #line do
      w = w + vim.fn.strdisplaywidth(line[j][1])
    end
    widths[i], widest = w, math.max(widest, w)
  end
  -- One column of margin on the right, but for a border, which its lines already fill.
  local inner = bordered and widest or math.max(width and (width - indent) or 0, widest + 1)
  for i, line in ipairs(lines) do
    for j = 2, #line do
      local hl = line[j][2]
      -- A button keeps its own background over the block's; text takes the block's.
      if type(hl) == "string" and hl:find("^GrButton") then
        line[j][2] = { "GrThread", hl }
      else
        line[j][2] = { hl, "GrThread" }
      end
    end
    table.insert(line, { string.rep(" ", inner - widths[i]), "GrThread" })
  end
end

-- The width each buffer's comments last wrapped to, from a window of it with the cursor.
local widths = {}

--- The columns text has in a window of buf, past the sign and number columns: the current window
--- when it shows buf, else the width it last had, else the widest. Floating windows, as previews,
--- never count. Virtual lines are the buffer's, one width for every window.
local function text_width(buf)
  local function width(win)
    if vim.api.nvim_win_get_config(win).relative ~= "" then
      return nil
    end
    local info = vim.fn.getwininfo(win)[1]
    return info.width - info.textoff
  end
  local current = vim.api.nvim_get_current_win()
  if vim.api.nvim_win_get_buf(current) == buf and width(current) then
    widths[buf] = width(current)
    return widths[buf]
  end
  if widths[buf] then
    return widths[buf]
  end
  local widest
  for _, win in ipairs(vim.fn.win_findbuf(buf)) do
    local w = width(win)
    if w then
      widest = math.max(widest or 0, w)
    end
  end
  return widest or vim.o.columns
end

--- Forgets the width buf's comments last wrapped to, as when its window resizes.
function M.forget_width(buf)
  widths[buf] = nil
end

local function indent_of(buf, row)
  local text = vim.api.nvim_buf_get_lines(buf, row, row + 1, false)[1] or ""
  local ws = text:match("^%s*")
  local ts = vim.bo[buf].tabstop
  return #ws:gsub("\t", string.rep(" ", ts))
end

function M.clear(buf)
  if vim.api.nvim_buf_is_valid(buf) then
    vim.api.nvim_buf_clear_namespace(buf, M.ns, 0, -1)
  end
  M.placed[buf] = nil
  M.clicks[buf] = nil
end

--- Draws the threads of buffer buf's file from what is loaded, mapping their lines onto the
--- buffer's content.
function M.buffer(buf)
  if not vim.api.nvim_buf_is_valid(buf) then
    return
  end
  local w = where.where(buf)
  if not w then
    return
  end
  local root, path = w.root, w.path
  local r = repo.get(root)
  if r.me == nil then
    -- Whose comments get buttons to edit and delete them.
    return repo.me(r, function()
      M.buffer(buf)
    end)
  end
  if not w.rev and r.head then
    -- A comment here maps its lines onto the head's copy: read it now, so the box opens at once.
    cli.file_at(root, r.head, path, function() end)
  end
  local threads, sources = {}, {}
  for _, t in ipairs(r.threads) do
    if shown(t, w) then
      local src = source(r, t)
      if src then
        table.insert(threads, { t = t, src = src })
        sources[src] = true
      end
    end
  end
  generation[buf] = (generation[buf] or 0) + 1
  local gen = generation[buf]
  if #threads == 0 then
    return M.clear(buf)
  end

  local contents, pending = {}, vim.tbl_count(sources)
  for src in pairs(sources) do
    cli.file_at(root, src, path, function(content)
      contents[src] = content
      pending = pending - 1
      if pending == 0 and generation[buf] == gen and vim.api.nvim_buf_is_valid(buf) then
        M.draw(buf, threads, contents, w.side, root)
      end
    end)
  end
end

function M.draw(buf, threads, contents, side, root)
  local me = repo.get(root).me or nil
  M.clear(buf)
  local text = vim.api.nvim_buf_get_lines(buf, 0, -1, false)
  local count = #text
  if count == 0 then
    return
  end
  local maps = {}
  local placed = {}
  local clicks = {}
  for _, item in ipairs(threads) do
    local t, loc = item.t, item.t.location
    maps[item.src] = maps[item.src] or lines.mapper(contents[item.src], text)
    local map = maps[item.src]
    local first, last = 1, 1
    if loc.start_line then
      first = map(loc.start_line)
      last = math.max(map(loc.end_line or loc.start_line), first)
    end
    first, last = math.min(first, count), math.min(last, count)
    local hl = M.state_hl(t)
    local sign = config.sign(is_draft(t) and "draft" or t.state)
    -- The state's symbol on the first line, joined to the last by a bracket down the lines between.
    if sign then
      local glyphs = config.glyphs()
      for row = first, last do
        local text = row == first and sign or (row == last and glyphs.range_end or glyphs.range)
        vim.api.nvim_buf_set_extmark(buf, M.ns, row - 1, 0, { sign_text = text, sign_hl_group = hl, priority = 20 })
      end
    end
    local id = vim.api.nvim_buf_set_extmark(buf, M.ns, first - 1, 0, {
      end_row = last - 1,
      -- The line numbers of the thread's lines, so it is plain which lines act on it.
      number_hl_group = config.options.number_hl and hl or nil,
      priority = 20,
    })
    placed[id] = t.ref
    if config.options.inline then
      local whole_file = not loc.start_line
      local indent = whole_file and 0 or indent_of(buf, first - 1)
      -- One column spare, as a line filling the window would scroll it sideways.
      -- Bounded by box_width past the indent, however wide the window.
      local width = config.options.wrap and math.min(text_width(buf) - 1, indent + config.options.box_width) or nil
      local args = { t = t, indent = indent, side = side, width = width, view = M.view(root, t.ref), me = me }
      local virt, actions = M.thread_lines(t, indent, side, width, args.view, nil, me)
      local row = whole_file and 0 or last - 1
      local entry = { ref = t.ref, above = whole_file, lines = actions, args = args, row = row }
      clicks[row] = clicks[row] or {}
      table.insert(clicks[row], entry)
      entry.id = vim.api.nvim_buf_set_extmark(buf, M.ns, row, 0, {
        virt_lines = virt,
        virt_lines_above = whole_file,
      })
    end
  end
  M.placed[buf] = placed
  M.clicks[buf] = clicks
end

--- Redraws every loaded buffer of root's files.
function M.repo(root)
  for _, buf in ipairs(vim.api.nvim_list_bufs()) do
    if vim.api.nvim_buf_is_loaded(buf) then
      local w = where.where(buf)
      if w and w.root == root then
        M.buffer(buf)
      end
    end
  end
end

--- The threads drawn over row (1-based) of buf, as {ref, first, last} by first line.
function M.at(buf, row)
  buf = buf == 0 and vim.api.nvim_get_current_buf() or buf
  local out = {}
  local placed = M.placed[buf] or {}
  local marks = vim.api.nvim_buf_get_extmarks(
    buf,
    M.ns,
    { row - 1, 0 },
    { row - 1, -1 },
    { details = true, overlap = true }
  )
  for _, m in ipairs(marks) do
    if placed[m[1]] then
      table.insert(out, { ref = placed[m[1]], first = m[2] + 1, last = m[4].end_row + 1 })
    end
  end
  table.sort(out, function(a, b)
    return a.first > b.first
  end)
  return out
end

--- The thread and action a click lands on, from getmousepos(): nil off the threads' lines. Neovim
--- reports a click on virtual lines as on the line after them, at a row above that line's own.
--- The third value is whether it is a button, and the fourth the id of the comment it is on.
---@return string?, string?, boolean?, string?
function M.hit(pos)
  local win = pos.winid
  if not win or win == 0 or not vim.api.nvim_win_is_valid(win) or pos.line < 1 then
    return nil
  end
  local buf = vim.api.nvim_win_get_buf(win)
  local clicks = M.clicks[buf]
  if not clicks then
    return nil
  end
  local seq = {}
  local function push(entries, above)
    for _, e in ipairs(entries or {}) do
      if e.above == above then
        for _, l in ipairs(e.lines) do
          table.insert(seq, { ref = e.ref, spans = l })
        end
      end
    end
  end
  local line = pos.line
  local top = vim.fn.screenpos(win, line, 1).row
  local index
  if top > 0 and pos.screenrow < top then
    -- Between line - 1 and line: those under the one, then those above the other.
    push(clicks[line - 2], false)
    push(clicks[line - 1], true)
    index = #seq - (top - pos.screenrow) + 1
  else
    -- Under the buffer's last line, past its text.
    local text = vim.api.nvim_buf_get_lines(buf, line - 1, line, false)[1] or ""
    local bottom = vim.fn.screenpos(win, line, math.max(#text, 1)).row
    if bottom == 0 or pos.screenrow <= bottom then
      return nil
    end
    push(clicks[line - 1], false)
    index = pos.screenrow - bottom
  end
  local hit = seq[index]
  if not hit then
    return nil
  end
  local col = pos.wincol - vim.fn.getwininfo(win)[1].textoff
  for _, span in ipairs(hit.spans) do
    if col >= span[1] and col <= span[2] then
      return hit.ref, span[3], true, hit.spans.comment
    end
  end
  return hit.ref, hit.spans.default, false, hit.spans.comment
end

--- Redraws thread ref's comments in buf with button action in hl, or with no hl, as they were.
function M.light(buf, ref, action, hl)
  for _, entries in pairs(M.clicks[buf] or {}) do
    for _, e in ipairs(entries) do
      if e.ref == ref and e.id and vim.api.nvim_buf_is_valid(buf) then
        local a = e.args
        local virt =
          M.thread_lines(a.t, a.indent, a.side, a.width, a.view, hl and { action = action, hl = hl } or nil, a.me)
        pcall(vim.api.nvim_buf_set_extmark, buf, M.ns, e.row, 0, {
          id = e.id,
          virt_lines = virt,
          virt_lines_above = e.above,
        })
      end
    end
  end
end

--- The first and last lines of thread ref as drawn in buf, if it is.
function M.range_of(buf, ref)
  for id, r in pairs(M.placed[buf] or {}) do
    if r == ref then
      local m = vim.api.nvim_buf_get_extmark_by_id(buf, M.ns, id, { details = true })
      if m[1] then
        return m[1] + 1, (m[3].end_row or m[1]) + 1
      end
    end
  end
end

--- The threads drawn in buf, by the line their comments hang from: { ref, first, last, lines },
--- lines being how many virtual lines draw it, sorted by last.
function M.drawn(buf)
  buf = buf == 0 and vim.api.nvim_get_current_buf() or buf
  local out = {}
  local counts = {}
  for _, entries in pairs(M.clicks[buf] or {}) do
    for _, e in ipairs(entries) do
      counts[e.ref] = #e.lines
    end
  end
  for id, ref in pairs(M.placed[buf] or {}) do
    local m = vim.api.nvim_buf_get_extmark_by_id(buf, M.ns, id, { details = true })
    if m[1] then
      table.insert(out, { ref = ref, first = m[1] + 1, last = (m[3].end_row or m[1]) + 1, lines = counts[ref] or 0 })
    end
  end
  table.sort(out, function(a, b)
    return a.last < b.last
  end)
  return out
end

--- The first lines of the threads drawn in buf, sorted.
function M.rows(buf)
  buf = buf == 0 and vim.api.nvim_get_current_buf() or buf
  local rows = {}
  local placed = M.placed[buf] or {}
  for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, M.ns, 0, -1, {})) do
    if placed[m[1]] then
      table.insert(rows, m[2] + 1)
    end
  end
  table.sort(rows)
  return rows
end

return M
