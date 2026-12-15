-- gr in Neovim: comment on the lines of a file from its buffer, and see the change's threads there.
local cli = require("gr.cli")
local config = require("gr.config")
local lines = require("gr.lines")
local render = require("gr.render")
local repo = require("gr.repo")
local ui = require("gr.ui")
local where = require("gr.where")

local M = {}

local function notify(msg, level)
  vim.notify("gr: " .. msg, level or vim.log.levels.INFO)
end

local function report(err)
  if err then
    notify(err, vim.log.levels.ERROR)
  end
end

local root_of = where.root

--- Reloads root's change and threads and redraws its buffers.
---@param root? string default: the current buffer's repository
---@param cb? fun(err?: string, r?: gr.Repo)
function M.refresh(root, cb)
  root = root or root_of()
  if not root then
    return (cb or report)("not in a git repository")
  end
  repo.load(root, { force = true }, cb or report)
end

--- Reloads after a write through gr, then calls cb.
local function after_write(root, cb)
  return function(err, out)
    if err then
      return cb(err)
    end
    repo.load(root, { force = true }, function(e)
      cb(e, out)
    end)
  end
end

--- Checks that lines first to last of target's file are in the diff a comment on target goes on,
--- the whole diff's or its commit's, and that rev, the commit a diff view's buffer shows, is still
--- that diff's side. Calls cb(err, target) with the lines set.
local function in_diff(r, target, first, last, rev, cb)
  local function check(diff, what)
    if rev and rev ~= (target.side == "old" and diff.from or diff.to) then
      return cb(what .. " has moved since this diff opened; open it again with :Gr diff")
    end
    local f = repo.file_in(diff, target.path)
    if not f then
      return cb(string.format("%s is not in %s", target.path, what))
    end
    if first and not repo.in_hunks(f, target.side, first, last) then
      return cb(string.format("lines %d-%d of %s are not in %s", first, last, target.path, what))
    end
    target.first, target.last = first, last
    cb(nil, target)
  end
  if target.commit then
    return repo.commit_diff(r, target.commit, function(err, diff)
      if err then
        return cb(err)
      end
      check(diff, "commit " .. target.commit:sub(1, 8))
    end)
  end
  if not r.diff then
    -- No change yet: gr comment makes one for the current branch, and checks the lines itself.
    target.first, target.last = first, last
    return cb(nil, target)
  end
  check(r.diff, "change #" .. r.change.seq .. "'s diff")
end

--- Works out where a comment on lines first to last of buf goes, or on its whole file without
--- lines. A file's buffer may have moved its lines with edits of its own, so they are mapped onto
--- the change's head, where gr counts them. Calls cb(err, target).
--- With opts.cached, it goes on what is loaded, when anything is, rather than reloading first.
---@param cb fun(err?: string, target?: { root: string, path: string, side: string, commit?: string, first?: integer, last?: integer })
---@param opts? { cached?: boolean }
function M.locate_lines(buf, first, last, cb, opts)
  local w = where.where(buf)
  if not w then
    return cb("not a file in a git repository")
  end
  local root, path = w.root, w.path
  -- The head may have moved since the last load.
  local load = function(cb2)
    repo.load(root, { force = true }, cb2)
  end
  if opts and opts.cached and repo.get(root).loaded_at then
    load = function(cb2)
      cb2(nil, repo.get(root))
    end
  end
  load(function(err, r)
    if err then
      return cb(err)
    end
    local target = { root = root, path = path, side = w.side, commit = w.commit }
    if w.rev then
      -- The buffer is the file at the diff's side, so its lines are the diff's.
      return in_diff(r, target, first, last, w.rev, cb)
    end
    local function check(head)
      cli.file_at(root, head, path, function(committed)
        if #committed == 0 then
          return cb(path .. " is not in " .. head:sub(1, 8))
        end
        if not first then
          return in_diff(r, target, nil, nil, nil, cb)
        end
        -- The buffer may have gone while git read the file.
        if not vim.api.nvim_buf_is_valid(buf) then
          return cb("the buffer was closed")
        end
        local text = vim.api.nvim_buf_get_lines(buf, 0, -1, false)
        local s, e = lines.range(lines.mapper(text, committed), first, last)
        if not s then
          return cb(string.format("lines %d-%d have changes that are not committed", first, last))
        end
        in_diff(r, target, s, e, nil, cb)
      end)
    end
    if not r.head then
      return cb("no commit to comment on")
    end
    check(r.head)
  end)
end

--- Starts a thread on a target from locate_lines, or on the whole change with target.path unset.
---@param cb fun(err?: string, thread?: table)
function M.post(target, body, publish, cb)
  local r = repo.get(target.root)
  local args = vim.list_extend({ "comment" }, repo.change_args(r))
  if target.commit then
    vim.list_extend(args, { "--commit", target.commit })
  end
  if target.path then
    vim.list_extend(args, { "-p", target.path })
  end
  if target.side == "old" then
    vim.list_extend(args, { "--side", "old" })
  end
  if target.first then
    vim.list_extend(args, { "-l", target.first .. "-" .. target.last })
  end
  vim.list_extend(args, { "-F", "-" })
  if publish then
    table.insert(args, "--publish")
  end
  cli.gr(target.root, args, { stdin = body }, after_write(target.root, cb))
end

local function posted(publish)
  return function(err, t)
    if err then
      return report(err)
    end
    notify(publish and ("published #" .. t.ref) or ("#" .. t.ref .. " added to your draft review"))
  end
end

--- Opens a box titled title to write a comment in, posted on the target locate calls back with.
--- The box opens at once; locate runs meanwhile, and posting waits for it. When it fails, the box
--- stays open with what was written.
local function compose_on(title, locate, box)
  local result
  local waiting
  locate(function(err, target)
    result = { err = err, target = target }
    if err then
      report(err)
    end
    if waiting then
      waiting()
    end
  end)
  local function open(text)
    ui.compose({
      title = title,
      text = text,
      anchor = box and box.anchor,
      key = box and box.key,
      publish = true,
      on_submit = function(text, publish)
        local function post()
          waiting = nil
          if result.err then
            report(result.err)
            return open(text)
          end
          M.post(result.target, text, publish, posted(publish))
        end
        if result then
          return post()
        end
        waiting = post
      end,
    })
  end
  open()
end

local function lines_title(path, first, last)
  return "Comment on " .. path .. ":" .. first .. (last ~= first and ("-" .. last) or "")
end

--- Opens a box to comment on lines first to last of buf, by default the current buffer.
function M.comment(first, last, buf)
  buf = buf or vim.api.nvim_get_current_buf()
  -- What is loaded refuses a comment that cannot go anywhere before it is written; a reload
  -- checks it again while it is.
  M.locate_lines(buf, first, last, function(err, target)
    if err then
      return report(err)
    end
    -- Under the comments of a thread already on its last line, as a reply goes, else under the lines.
    local anchor = { win = vim.api.nvim_get_current_win(), buf = buf, first = first, last = last }
    for _, d in ipairs(render.drawn(buf)) do
      if d.last == last then
        local under = M.under_box(d.ref)
        if under then
          anchor = vim.tbl_extend("force", under, { first = first, last = last })
        end
      end
    end
    compose_on(lines_title(target.path, target.first, target.last), function(cb)
      M.locate_lines(buf, first, last, cb)
    end, {
      anchor = anchor,
      key = table.concat({ target.root, target.side, target.commit or "", target.path, first, last }, ":"),
    })
  end, { cached = true })
end

--- Opens a box to comment on the current buffer's whole file.
function M.comment_file()
  local buf = vim.api.nvim_get_current_buf()
  M.locate_lines(buf, nil, nil, function(err, target)
    if err then
      return report(err)
    end
    compose_on("Comment on " .. target.path, function(cb)
      M.locate_lines(buf, nil, nil, cb)
    end, { key = table.concat({ target.root, target.side, target.commit or "", target.path }, ":") })
  end, { cached = true })
end

--- Opens a box for a top-level comment on the change.
function M.comment_change()
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  compose_on("Comment on the change", function(cb)
    cb(nil, { root = root })
  end, { key = root })
end

--- The ref of the thread at the cursor, the innermost when they nest. Its comments are drawn
--- under its last line, where the cursor cannot go, so the line below them finds it too.
function M.thread_at_cursor()
  local buf = vim.api.nvim_get_current_buf()
  local row = vim.api.nvim_win_get_cursor(0)[1]
  local at = render.at(buf, row)
  if at[1] then
    return at[1].ref
  end
  for _, t in ipairs(render.at(buf, row - 1)) do
    if t.last == row - 1 then
      return t.ref
    end
  end
end

local function with_thread(ref, cb)
  ref = (ref and ref ~= "") and ref or M.thread_at_cursor()
  if not ref then
    return report("no thread here; pass its number")
  end
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  -- What is loaded opens a thread or a box at once; a thread it does not have yet waits for a load.
  local r = repo.get(root)
  local load = (r.loaded_at and repo.thread(r, ref)) and repo.current
    or function(root_, cb_)
      repo.load(root_, nil, cb_)
    end
  load(root, function(err, loaded)
    if err then
      return report(err)
    end
    cb(loaded, ref, repo.thread(loaded, ref))
  end)
end

local function gr_write(root, args, stdin, done)
  cli.gr(
    root,
    args,
    { stdin = stdin },
    after_write(root, function(err)
      if err then
        return report(err)
      end
      if done then
        done()
      end
    end)
  )
end

--- Replies to thread ref, then calls cb(err).
function M.reply(root, ref, body, cb)
  local args = vim.list_extend({ "reply", ref }, repo.change_args(repo.get(root)))
  cli.gr(root, vim.list_extend(args, { "-F", "-" }), { stdin = body }, after_write(root, cb))
end

--- Sets thread ref's state: "resolve", "address", or "reopen".
function M.set_state(root, ref, verb, cb)
  local args = vim.list_extend({ verb, ref }, repo.change_args(repo.get(root)))
  cli.gr(root, args, nil, after_write(root, cb))
end

--- Shows thread ref, or the one at the cursor, in a float with keys to act on it.
function M.thread(ref)
  with_thread(ref, function(r, ref, t)
    if not t then
      return report("no thread " .. ref .. " in this change")
    end
    local root = r.root
    repo.me(r, function(me)
      local function reopen()
        vim.schedule(function()
          M.thread(ref)
        end)
      end
      local function verb(v)
        return function()
          M.set_state(root, ref, v, function(err)
            report(err)
            if not err then
              notify("#" .. ref .. " " .. (v == "address" and "addressed" or v .. "d"))
            end
          end)
        end
      end
      ui.thread(t, {
        {
          key = "r",
          desc = "reply",
          -- The thread stays open over the reply, to read while writing it.
          keep = true,
          fn = function(_, float)
            ui.compose({
              title = "Reply to #" .. ref,
              submit_label = "reply",
              key = "reply:" .. root .. ":" .. ref,
              anchor = { under = float.win },
              on_close = function(sent)
                if not sent and vim.api.nvim_win_is_valid(float.win) then
                  vim.api.nvim_set_current_win(float.win)
                end
              end,
              on_submit = function(body)
                float.close()
                M.reply(root, ref, body, function(err)
                  report(err)
                  if not err then
                    reopen()
                  end
                end)
              end,
            })
          end,
        },
        {
          key = "x",
          desc = t.state == "resolved" and "reopen" or "resolve",
          fn = verb(t.state == "resolved" and "reopen" or "resolve"),
        },
        { key = "a", desc = "address", fn = verb("address") },
      }, {
        mine = function(c)
          return me ~= nil and c.author.name == me
        end,
        comment_actions = {
          {
            key = "e",
            desc = "edit",
            -- Edited under the thread, as a reply is.
            keep = true,
            fn = function(c, float)
              if not c then
                return report("put the cursor on a comment to edit it")
              end
              M.edit_comment(root, ref, c, { under = float })
            end,
          },
          {
            key = "D",
            desc = "delete",
            fn = function(c)
              if not c then
                return report("put the cursor on a comment to delete it")
              end
              M.delete_comment(r, t, c, reopen)
            end,
          },
        },
      })
    end)
  end)
end

--- Opens a box to edit comment c of thread ref: under the float opts.under, { win, close }, which
--- opens again after, or beside opts.anchor's lines.
function M.edit_comment(root, ref, c, opts)
  opts = opts or {}
  local float = opts.under
  ui.compose({
    title = "Edit comment on #" .. ref,
    body = c.body,
    submit_label = "save",
    anchor = float and { under = float.win } or opts.anchor,
    on_close = function(sent)
      if float and not sent and vim.api.nvim_win_is_valid(float.win) then
        vim.api.nvim_set_current_win(float.win)
      end
    end,
    on_submit = function(body)
      if float then
        float.close()
      end
      gr_write(root, { "edit", c.id, "-F", "-" }, body, function()
        if float then
          vim.schedule(function()
            M.thread(ref)
          end)
        end
      end)
    end,
  })
end

--- Deletes comment c of thread t, or the thread when c is its first, after asking, then calls
--- after if the thread is still there.
function M.delete_comment(r, t, c, after)
  local first = c.id == t.comments[1].id
  local what = first and ("thread #" .. t.ref) or "this comment"
  if vim.fn.confirm("Delete " .. what .. "?", "&Yes\n&No", 2) ~= 1 then
    return
  end
  local args = first and { "delete", "--thread", t.ref } or { "delete", c.id }
  gr_write(r.root, vim.list_extend(args, repo.change_args(r)), nil, function()
    notify("deleted " .. what)
    if not first and after then
      after()
    end
  end)
end

--- Acts on thread ref, or the one at the cursor: verb is "resolve", "address", or "reopen".
function M.state(verb, ref)
  with_thread(ref, function(r, ref)
    M.set_state(r.root, ref, verb, report)
  end)
end

--- Opens a box to reply to thread ref, or the one at the cursor.
function M.reply_box(ref)
  with_thread(ref, function(r, ref)
    ui.compose({
      title = "Reply to #" .. ref,
      submit_label = "reply",
      key = "reply:" .. r.root .. ":" .. ref,
      anchor = M.under_box(ref),
      on_submit = function(body)
        M.reply(r.root, ref, body, report)
      end,
    })
  end)
end

-- The rows a box to write in takes, borders included, as ui.compose opens it.
local compose_rows = 12

--- Where a box to write in goes to sit under thread ref's comments in the current window, as the
--- TUI's reply does: an anchor for ui.compose, or nil when the thread is not drawn there. Scrolls
--- the window to make room.
function M.under_box(ref)
  local win, buf = vim.api.nvim_get_current_win(), vim.api.nvim_get_current_buf()
  local d
  for _, x in ipairs(render.drawn(buf)) do
    if x.ref == ref then
      d = x
    end
  end
  if not d or d.lines == 0 then
    return nil
  end
  local function place()
    local text = vim.api.nvim_buf_get_lines(buf, d.last - 1, d.last, false)[1] or ""
    local end_row = vim.fn.screenpos(win, d.last, math.max(#text, 1)).row
    if end_row == 0 then
      return nil
    end
    -- The editor row (0-based) under the comments; in a box, over the blank line it ends with.
    local row = end_row + d.lines - (config.options.box and 1 or 0)
    local bottom = vim.fn.win_screenpos(win)[1] + vim.api.nvim_win_get_height(win) - 1
    if row + compose_rows > bottom then
      return nil
    end
    return row
  end
  M.reveal(d)
  local row = place()
  if not row then
    vim.fn.winrestview({ topline = d.last, topfill = 0 })
    row = place()
  end
  if not row then
    return nil
  end
  local info = vim.fn.getwininfo(win)[1]
  local first = vim.api.nvim_buf_get_lines(buf, d.first - 1, d.first, false)[1] or ""
  local indent = vim.fn.strdisplaywidth(first:match("^%s*"))
  local width = math.min(info.width - info.textoff - indent - 2, config.options.box_width - 2)
  return {
    win = win,
    buf = buf,
    first = d.first,
    last = d.last,
    at = { row = row, col = info.wincol - 1 + info.textoff + indent, width = width },
  }
end
--- Fills the quickfix list with the change's threads: filter names which, as repo.filters, and
--- defaults to the show option.
function M.quickfix(filter)
  local keep = repo.filter(filter)
  if not keep then
    return report("threads takes " .. table.concat(repo.filter_names, ", "))
  end
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  repo.current(root, function(err, r)
    if err then
      return report(err)
    end
    local items = {}
    for _, t in ipairs(r.threads) do
      if keep(t) then
        local c = t.comments[1]
        local text = string.format(
          "#%s [%s%s] %s: %s",
          t.ref,
          t.state,
          t.draft and ", draft" or "",
          c and c.author.name or "",
          c and vim.split(vim.trim(c.body), "\n")[1] or ""
        )
        local loc = t.location
        local item = { text = text }
        if loc.path and loc.path:sub(1, 1) ~= "/" then
          item.filename = vim.fs.joinpath(root, loc.path)
          item.lnum = loc.start_line or 1
        elseif loc.path then
          item.text = "commit " .. loc.commit:sub(1, 8) .. " message: " .. text
        end
        table.insert(items, item)
      end
    end
    local title = r.change and ("gr change #" .. r.change.seq .. " threads") or "gr: no change"
    vim.fn.setqflist({}, " ", { title = title, items = items })
    vim.cmd.copen()
  end)
end

--- Fills the quickfix list with the files of the change's whole diff, reviewed ones checked.
function M.files()
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  repo.current(root, function(err, r)
    if err then
      return report(err)
    end
    if not r.diff then
      return report("no change for this branch")
    end
    local items = {}
    for _, f in ipairs(r.diff.files) do
      local text = string.format(
        "[%s] %s +%d -%d%s",
        f.reviewed and "x" or " ",
        f.status,
        f.added,
        f.deleted,
        f.ignored and " ignored" or ""
      )
      local lnum = f.hunks[1] and math.max(f.hunks[1].new_start, 1) or 1
      table.insert(items, { filename = vim.fs.joinpath(root, f.path), lnum = lnum, text = text })
    end
    vim.fn.setqflist({}, " ", { title = "gr change #" .. r.change.seq .. " files", items = items })
    vim.cmd.copen()
  end)
end

local verdicts = {
  comment = {},
  approve = { "--approve" },
  ["request-changes"] = { "--request-changes" },
}

--- Submits the draft review with verdict "comment", "approve", or "request-changes", and a summary.
function M.submit_review(root, verdict, body, cb)
  local args = vim.list_extend({ "submit" }, repo.change_args(repo.get(root)))
  vim.list_extend(args, verdicts[verdict])
  cli.gr(root, vim.list_extend(args, { "-F", "-" }), { stdin = body }, after_write(root, cb))
end

--- Asks for a verdict unless given, then for a summary unless now is set, and submits the draft
--- review. The verdicts offered include each without a summary, as the TUI's A, R, and C.
function M.submit(verdict, now)
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  local function submitted(v)
    return function(err)
      report(err)
      if not err then
        notify("review submitted: " .. v)
      end
    end
  end
  local function ask_summary(v, skip)
    if skip then
      return M.submit_review(root, v, "", submitted(v))
    end
    ui.compose({
      title = "Submit review: " .. v,
      submit_label = "submit",
      key = "submit:" .. root,
      allow_empty = true,
      on_submit = function(body)
        M.submit_review(root, v, body, submitted(v))
      end,
    })
  end
  if verdict and verdict ~= "" then
    if not verdicts[verdict] then
      return report("submit takes comment, approve, or request-changes")
    end
    return ask_summary(verdict, now)
  end
  local choices = {}
  for _, skip in ipairs(now and { true } or { false, true }) do
    for _, v in ipairs({ "approve", "request-changes", "comment" }) do
      table.insert(choices, { verdict = v, skip = skip })
    end
  end
  vim.ui.select(choices, {
    prompt = "Verdict",
    format_item = function(c)
      return c.verdict:gsub("-", " ") .. (c.skip and ", no summary" or "")
    end,
  }, function(c)
    if c then
      ask_summary(c.verdict, c.skip)
    end
  end)
end

--- Discards the draft review, after asking.
function M.discard()
  local root = root_of()
  if not root or vim.fn.confirm("Discard your draft review?", "&Yes\n&No", 2) ~= 1 then
    return
  end
  gr_write(root, vim.list_extend({ "discard" }, repo.change_args(repo.get(root))), nil, function()
    notify("draft review discarded")
  end)
end

--- What a pull changed, as gr says it: "2 reviews, 3 threads, 4 comments (1 outdated), 1 resolved".
local function pulled_summary(p)
  local function plural(n, one)
    return n .. " " .. one .. (n == 1 and "" or "s")
  end
  local s =
    table.concat({ plural(p.reviews, "review"), plural(p.threads, "thread"), plural(p.comments, "comment") }, ", ")
  if p.outdated > 0 then
    s = s .. " (" .. p.outdated .. " outdated)"
  end
  for _, k in ipairs({ "edited", "resolved", "reopened", "removed" }) do
    if p[k] > 0 then
      s = s .. ", " .. p[k] .. " " .. k
    end
  end
  return s
end

--- Pulls the reviews and comments of pull request spec, a number or URL, into root's change, then
--- calls cb(err, pulled) with what gr printed. With no spec, the one the change was pulled from,
--- else its branch's.
function M.pull_github(root, spec, cb)
  local args = { "github", "pull" }
  if spec and spec ~= "" then
    table.insert(args, spec)
  end
  cli.gr(root, vim.list_extend(args, repo.change_args(repo.get(root))), nil, after_write(root, cb))
end

--- Pulls the change's reviews and comments from GitHub, from pull request spec if given, asking
--- for one when gr finds none.
function M.pull(spec)
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  local function pull(s)
    notify("pulling from GitHub...")
    M.pull_github(root, s, function(err, p)
      -- A branch with no pull request, or a change of no branch.
      if err and (err:find("no pull request", 1, true) or err:find("name its pull request", 1, true)) then
        return vim.ui.input({ prompt = err .. "; link one (number or URL): " }, function(input)
          input = input and vim.trim(input)
          if input and input ~= "" then
            pull(input)
          end
        end)
      end
      report(err)
      if not err then
        notify("pulled " .. p.pr .. ": " .. pulled_summary(p))
      end
    end)
  end
  pull(spec)
end

--- Marks buffer buf's file reviewed, or unmarks it: in the commit a diff view shows, else in the
--- change's whole diff. Calls cb(err) when done, or reports.
function M.mark(reviewed, buf, cb)
  local w = where.where(buf or vim.api.nvim_get_current_buf())
  cb = cb or report
  if not w then
    return cb("not a file in a git repository")
  end
  local args = vim.list_extend({ reviewed and "mark" or "unmark" }, repo.change_args(repo.get(w.root)))
  if w.commit then
    vim.list_extend(args, { "--commit", w.commit })
  end
  cli.gr(
    w.root,
    vim.list_extend(args, { "-p", w.path }),
    nil,
    after_write(w.root, function(err)
      if not err then
        notify(w.path .. (reviewed and " marked reviewed" or " marked unreviewed"))
      end
      cb(err)
    end)
  )
end

--- Shows or hides threads' comments under their lines.
function M.toggle(on)
  if on == nil then
    on = not config.options.inline
  end
  config.options.inline = on
  for root in pairs(repo.repos) do
    render.repo(root)
  end
end

--- Does a click's action on thread ref of root: see render.thread_lines.
function M.act(root, ref, action)
  if not action then
    return
  elseif action == "fold" then
    render.toggle_view(root, ref, "folded")
  elseif action == "expand" then
    render.toggle_view(root, ref, "expanded")
  elseif action == "open" then
    M.thread(ref)
  elseif action == "reply" then
    M.reply_box(ref)
  elseif action == "resolve" or action == "reopen" then
    M.state(action, ref)
  elseif action:match("^copy:") then
    local id = action:match("^copy:(.+)$")
    local t = repo.thread(repo.get(root), ref)
    for _, c in ipairs(t and t.comments or {}) do
      if c.id == id then
        local body = (c.body:gsub("\r", ""))
        vim.fn.setreg('"', body)
        -- And the clipboard, when Neovim has one.
        pcall(vim.fn.setreg, "+", body)
        notify("copied " .. c.author.name .. "'s comment")
      end
    end
  elseif action:match("^edit:") or action:match("^delete:") then
    local verb, id = action:match("^(%a+):(.+)$")
    local r = repo.get(root)
    local t = repo.thread(r, ref)
    for _, c in ipairs(t and t.comments or {}) do
      if c.id == id then
        if verb == "edit" then
          -- Under the thread's comments, as a reply.
          return M.edit_comment(root, ref, c, { anchor = M.under_box(ref) })
        end
        return M.delete_comment(r, t, c)
      end
    end
  end
end

-- The button the mouse is over: { buf, ref, action }.
local hovered

--- Acts on what the mouse last clicked, if it was a thread's comments. A button flashes first.
function M.click()
  local pos = vim.fn.getmousepos()
  if ui.click(pos) then
    return
  end
  local ref, action, button = render.hit(pos)
  -- A click on a comment's text is the mouse's as anywhere, to move and select.
  if not ref or not action then
    return
  end
  local buf = vim.api.nvim_win_get_buf(pos.winid)
  local w = where.where(buf)
  if not w then
    return
  end
  if not button then
    return M.act(w.root, ref, action)
  end
  render.light(buf, ref, action, "GrButtonActive")
  vim.cmd.redraw()
  vim.defer_fn(function()
    local still = hovered and hovered.buf == buf and hovered.ref == ref and hovered.action == action
    render.light(buf, ref, action, still and "GrButtonHover" or nil)
    M.act(w.root, ref, action)
  end, 120)
end

--- Lights the button the mouse is over, and puts out the one it left.
function M.hover()
  local pos = vim.fn.getmousepos()
  ui.hover(pos)
  local ref, action, button = render.hit(pos)
  local now = button and { buf = vim.api.nvim_win_get_buf(pos.winid), ref = ref, action = action } or nil
  if vim.deep_equal(now, hovered) then
    return
  end
  if hovered then
    render.light(hovered.buf, hovered.ref, hovered.action, nil)
  end
  hovered = now
  if now then
    render.light(now.buf, now.ref, now.action, "GrButtonHover")
  end
end

--- Folds thread ref, or the one at the cursor, to its header, or unfolds it.
function M.fold(ref)
  with_thread(ref, function(r, ref)
    render.toggle_view(r.root, ref, "folded")
  end)
end

--- Shows every line of thread ref's comments, or the one at the cursor's, or max_lines again.
function M.expand(ref)
  with_thread(ref, function(r, ref)
    render.toggle_view(r.root, ref, "expanded")
  end)
end

-- What :Gr show goes through with no argument.
local show_cycle = { unresolved = "all", all = "resolved", resolved = "unresolved" }

--- Shows the threads filter names in buffers, as repo.filters, or with none, the next of
--- unresolved, all, and resolved.
function M.show(filter)
  if not filter or filter == "" then
    filter = show_cycle[config.options.show] or "unresolved"
  end
  if not repo.filters[filter] then
    return report("show takes " .. table.concat(repo.filter_names, ", "))
  end
  config.options.show = filter
  for root in pairs(repo.repos) do
    render.repo(root)
  end
  notify("showing " .. filter .. " threads")
end

--- Wraps comments shown inline to the window's width, or stops wrapping them.
function M.wrap(on)
  if on == nil then
    on = not config.options.wrap
  end
  config.options.wrap = on
  for root in pairs(repo.repos) do
    render.repo(root)
  end
end

--- Moves to the next (dir 1) or previous (dir -1) thread in the buffer.
function M.jump(dir)
  local drawn = render.drawn(0)
  local cur = vim.api.nvim_win_get_cursor(0)[1]
  local target
  -- By the line each thread's comments hang from, its last.
  if dir < 0 then
    for i = #drawn, 1, -1 do
      if drawn[i].last < cur then
        target = drawn[i]
        break
      end
    end
  else
    for _, d in ipairs(drawn) do
      if d.last > cur then
        target = d
        break
      end
    end
  end
  if not target then
    return
  end
  vim.api.nvim_win_set_cursor(0, { target.last, 0 })
  M.reveal(target)
end

--- Scrolls the window so thread d of render.drawn shows whole: its lines and comments, or when
--- they do not fit, its comments from the line they hang from.
function M.reveal(d)
  local win = vim.api.nvim_get_current_win()
  local height = vim.api.nvim_win_get_height(win)
  local needed = d.last - d.first + 1 + d.lines
  local view = vim.fn.winsaveview()
  local top = needed <= height and d.first or d.last
  -- Only when some of it is out of sight, so a thread in view does not jump.
  local bottom = vim.fn.line("w$")
  local hidden = d.first < view.topline
    or d.last >= bottom
    or vim.fn.screenpos(win, d.last, 1).row + d.lines > vim.fn.win_screenpos(win)[1] + height - 1
  if hidden then
    vim.fn.winrestview({ topline = top, topfill = 0 })
  end
end
--- Follows change n in this repository in place of the current branch's, or the current branch's
--- again with no n.
function M.pin(n)
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  repo.get(root).pinned = (n and n ~= "") and n or nil
  M.refresh(root, function(err, r)
    report(err)
    if not err and r.change then
      notify("following change #" .. r.change.seq)
    end
  end)
end

--- Opens gr's TUI for the repository in a new tab.
function M.tui()
  local root = root_of()
  if not root then
    return report("not in a git repository")
  end
  local cmd = { config.options.cmd, "-C", root }
  local r = repo.get(root)
  if r.pinned then
    vim.list_extend(cmd, { "--change", r.pinned })
  end
  vim.cmd.tabnew()
  vim.fn.jobstart(cmd, {
    term = true,
    on_exit = function()
      M.refresh(root, function() end)
    end,
  })
  vim.cmd.startinsert()
end

--- A short summary for a statusline: the change and its unresolved threads.
function M.status(buf)
  local w = where.where(buf or vim.api.nvim_get_current_buf())
  local root = w and w.root
  local r = root and repo.repos[root]
  if not r or not r.change then
    return ""
  end
  local c = r.change.threads
  return string.format("gr #%d %d open %d addressed", r.change.seq, c.open, c.addressed)
end

local subcommands = {
  comment = function(a)
    if a.args[1] == "file" then
      return M.comment_file()
    elseif a.args[1] == "change" then
      return M.comment_change()
    end
    M.comment(a.line1, a.line2)
  end,
  thread = function(a)
    M.thread(a.args[1])
  end,
  reply = function(a)
    M.reply_box(a.args[1])
  end,
  resolve = function(a)
    M.state("resolve", a.args[1])
  end,
  address = function(a)
    M.state("address", a.args[1])
  end,
  reopen = function(a)
    M.state("reopen", a.args[1])
  end,
  threads = function(a)
    if config.options.picker == "telescope" then
      return require("gr.telescope").threads({ filter = a.args[1] })
    end
    M.quickfix(a.args[1])
  end,
  submit = function(a)
    M.submit(a.args[1], a.bang)
  end,
  discard = M.discard,
  pull = function(a)
    M.pull(a.args[1])
  end,
  mark = function()
    M.mark(true)
  end,
  unmark = function()
    M.mark(false)
  end,
  toggle = function()
    M.toggle()
  end,
  wrap = function()
    M.wrap()
  end,
  show = function(a)
    M.show(a.args[1])
  end,
  fold = function(a)
    M.fold(a.args[1])
  end,
  expand = function(a)
    M.expand(a.args[1])
  end,
  refresh = function()
    M.refresh()
  end,
  change = function(a)
    M.pin(a.args[1])
  end,
  next = function()
    M.jump(1)
  end,
  prev = function()
    M.jump(-1)
  end,
  tui = M.tui,
  files = function()
    if config.options.picker == "telescope" then
      return require("gr.telescope").files()
    end
    M.files()
  end,
  diff = function(a)
    require("gr.diff").open(a.args[1])
  end,
  commits = function()
    if config.options.picker == "telescope" then
      return require("gr.telescope").commits()
    end
    require("gr.diff").commits()
  end,
}

local completions = {
  comment = { "file", "change" },
  threads = repo.filter_names,
  show = repo.filter_names,
  submit = { "comment", "approve", "request-changes" },
}

-- What each command does, for :Gr alone to offer.
local descriptions = {
  { "comment", "comment on the line or selection" },
  { "comment file", "comment on the file" },
  { "comment change", "comment on the change" },
  { "thread", "show the thread at the cursor, to reply, resolve, or edit" },
  { "threads", "unresolved threads in the quickfix list" },
  { "next", "go to the next thread" },
  { "prev", "go to the previous thread" },
  { "toggle", "show or hide comments under their lines" },
  { "wrap", "wrap comments under their lines, or not" },
  { "show", "show unresolved, all, or resolved threads, in turn" },
  { "fold", "fold the thread here to its header, or unfold it" },
  { "expand", "show all of the thread here's comments, or fewer" },
  { "diff", "the change's diff in a new tab" },
  { "commits", "pick one of the change's commits to diff" },
  { "files", "the change's files in the quickfix list" },
  { "mark", "mark the file reviewed" },
  { "unmark", "unmark the file reviewed" },
  { "submit", "submit your review" },
  { "submit!", "submit your review without a summary" },
  { "discard", "discard your draft review" },
  { "pull", "pull the change's reviews from its GitHub pull request" },
  { "change", "follow the current branch's change again" },
  { "refresh", "reload the change's threads" },
  { "tui", "open gr's TUI in a new tab" },
}

--- Runs :Gr with the command's arguments; with none, offers every command to pick from.
function M.command(opts)
  local args = opts.fargs
  if #args == 0 then
    return vim.ui.select(descriptions, {
      prompt = "gr",
      format_item = function(d)
        return string.format("%-15s %s", d[1], d[2])
      end,
    }, function(d)
      if d then
        M.command({ fargs = vim.split(d[1], " "), line1 = opts.line1, line2 = opts.line2 })
      end
    end)
  end
  -- A bang goes on the subcommand, as :Gr submit!, or on :Gr itself.
  local name, bangs = table.remove(args, 1):gsub("!$", "")
  opts.bang = opts.bang or bangs > 0
  local sub = subcommands[name]
  if not sub then
    return report("no command " .. name)
  end
  sub({ args = args, line1 = opts.line1, line2 = opts.line2, bang = opts.bang })
end

function M.complete(arglead, cmdline)
  local words = vim.split(cmdline, "%s+", { trimempty = true })
  local n = #words - (arglead == "" and 0 or 1)
  local options = n <= 1 and vim.tbl_keys(subcommands) or completions[words[2]] or {}
  table.sort(options)
  return vim.tbl_filter(function(o)
    return vim.startswith(o, arglead)
  end, options)
end

--- Defines :Gr.
function M.create_command()
  vim.api.nvim_create_user_command("Gr", M.command, {
    nargs = "*",
    range = true,
    bang = true,
    desc = "gr code review",
    complete = M.complete,
  })
end

local group

function M.setup(opts)
  M.configured = true
  config.setup(opts)
  M.create_command()
  render.setup_highlights()
  group = vim.api.nvim_create_augroup("gr", { clear = true })
  vim.api.nvim_create_autocmd("User", {
    group = group,
    pattern = "GrLoaded",
    callback = function(ev)
      render.repo(ev.data.root)
    end,
  })
  vim.api.nvim_create_autocmd("BufWinEnter", {
    group = group,
    callback = function(ev)
      local w = where.where(ev.buf)
      if not w then
        return
      end
      local root = w.root
      -- A fresh load draws nothing new, so draw this buffer, which may be new.
      repo.load(root, nil, function(err)
        if not err then
          render.buffer(ev.buf)
        end
      end)
    end,
  })
  -- Edits move the lines threads are on; the marks follow them until the next draw maps them anew.
  vim.api.nvim_create_autocmd("BufWritePost", {
    group = group,
    callback = function(ev)
      render.buffer(ev.buf)
    end,
  })
  vim.api.nvim_create_autocmd("FocusGained", {
    group = group,
    callback = function()
      for root, r in pairs(repo.repos) do
        if r.loaded_at then
          repo.load(root, { force = true })
        end
      end
    end,
  })
  -- Comments wrap to their windows' width.
  vim.api.nvim_create_autocmd({ "WinResized", "VimResized" }, {
    group = group,
    callback = function()
      if not (config.options.inline and config.options.wrap) then
        return
      end
      local seen = {}
      for _, win in ipairs(vim.v.event.windows or vim.api.nvim_list_wins()) do
        local buf = vim.api.nvim_win_is_valid(win) and vim.api.nvim_win_get_buf(win)
        if buf and not seen[buf] and render.placed[buf] then
          seen[buf] = true
          render.forget_width(buf)
          render.buffer(buf)
        end
      end
    end,
  })
  -- A buffer in several windows wraps to the one with the cursor.
  vim.api.nvim_create_autocmd("WinEnter", {
    group = group,
    callback = function(ev)
      if
        config.options.inline
        and config.options.wrap
        and render.placed[ev.buf]
        and #vim.fn.win_findbuf(ev.buf) > 1
      then
        render.buffer(ev.buf)
      end
    end,
  })
  -- Clicks are watched rather than mapped, so the mouse does what it did everywhere else.
  local left, move = vim.keycode("<LeftMouse>"), vim.keycode("<MouseMove>")
  if config.options.mouse and config.options.hover then
    vim.o.mousemoveevent = true
  end
  vim.on_key(function(key)
    if not config.options.mouse then
      return
    end
    if key == left then
      vim.schedule(M.click)
    elseif key == move and config.options.hover then
      vim.schedule(M.hover)
    end
  end, vim.api.nvim_create_namespace("gr.mouse"))
  vim.api.nvim_create_autocmd("ColorScheme", {
    group = group,
    callback = render.setup_highlights,
  })
  require("gr.diff").setup(group)
  require("gr.menu").setup(group)
end

return M
