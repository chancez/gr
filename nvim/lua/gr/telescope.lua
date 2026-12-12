-- Telescope pickers for a change's threads, files, and commits: :Telescope gr threads, files, and
-- commits, or :Gr threads, files, and commits with picker = "telescope".
local repo = require("gr.repo")
local ui = require("gr.ui")
local where = require("gr.where")

local M = {}

local function report(err)
  vim.notify("gr: " .. err, vim.log.levels.ERROR)
end

--- Loads the current repository, then calls fn(r) when it has a change.
local function with_change(fn)
  local root = where.root()
  if not root then
    return report("not in a git repository")
  end
  repo.current(root, function(err, r)
    if err then
      return report(err)
    end
    if not r.change then
      return report("no change for this branch")
    end
    fn(r)
  end)
end

--- The change's threads: opts.filter names which, as repo.filters, and defaults to the show
--- option. <CR> goes to the thread, <C-o> opens it in a float, <C-r> replies, and <C-x> resolves
--- or reopens it.
function M.threads(opts)
  opts = opts or {}
  local keep = repo.filter(opts.filter) or repo.filter()
  local pickers = require("telescope.pickers")
  local finders = require("telescope.finders")
  local previewers = require("telescope.previewers")
  local actions = require("telescope.actions")
  local state = require("telescope.actions.state")
  local conf = require("telescope.config").values
  local gr = require("gr")
  with_change(function(r)
    local threads = vim.tbl_filter(keep, r.threads)
    pickers
      .new(opts, {
        prompt_title = "gr change #" .. r.change.seq .. " threads",
        finder = finders.new_table({
          results = threads,
          entry_maker = function(t)
            local loc = t.location
            local where_ = loc.path and (loc.path .. (loc.start_line and (":" .. loc.start_line) or "")) or "change"
            local c = t.comments[1]
            local first = c and vim.split(vim.trim(c.body), "\n")[1] or ""
            local bodies = vim.tbl_map(function(x)
              return x.body
            end, t.comments)
            local path = loc.path and loc.path:sub(1, 1) ~= "/" and vim.fs.joinpath(r.root, loc.path) or nil
            return {
              value = t,
              display = string.format("#%s %-9s %s  %s: %s", t.ref, t.state, where_, c and c.author.name or "", first),
              ordinal = table.concat({ t.ref, t.state, where_, table.concat(bodies, " ") }, " "),
              filename = path,
              lnum = path and (loc.start_line or 1) or nil,
            }
          end,
        }),
        sorter = conf.generic_sorter(opts),
        previewer = previewers.new_buffer_previewer({
          title = "Thread",
          define_preview = function(self, entry)
            local text = ui.thread_lines(entry.value)
            vim.api.nvim_buf_set_lines(self.state.bufnr, 0, -1, false, text)
            vim.bo[self.state.bufnr].filetype = "markdown"
            vim.wo[self.state.winid].wrap = true
            vim.wo[self.state.winid].linebreak = true
          end,
        }),
        attach_mappings = function(bufnr, map)
          local function chosen(fn)
            return function()
              local entry = state.get_selected_entry()
              actions.close(bufnr)
              if entry then
                fn(entry.value, entry)
              end
            end
          end
          actions.select_default:replace(chosen(function(t, entry)
            if not entry.filename then
              return gr.thread(t.ref)
            end
            vim.cmd.edit(vim.fn.fnameescape(entry.filename))
            pcall(vim.api.nvim_win_set_cursor, 0, { entry.lnum, 0 })
          end))
          for _, mode in ipairs({ "i", "n" }) do
            map(
              mode,
              "<C-o>",
              chosen(function(t)
                gr.thread(t.ref)
              end),
              { desc = "gr: open the thread" }
            )
            map(
              mode,
              "<C-r>",
              chosen(function(t)
                gr.reply_box(t.ref)
              end),
              { desc = "gr: reply" }
            )
            map(
              mode,
              "<C-x>",
              chosen(function(t)
                gr.state(t.state == "resolved" and "reopen" or "resolve", t.ref)
              end),
              { desc = "gr: resolve or reopen" }
            )
          end
          return true
        end,
      })
      :find()
  end)
end

--- The files of the change's whole diff, reviewed ones checked.
function M.files(opts)
  opts = opts or {}
  local pickers = require("telescope.pickers")
  local finders = require("telescope.finders")
  local conf = require("telescope.config").values
  with_change(function(r)
    pickers
      .new(opts, {
        prompt_title = "gr change #" .. r.change.seq .. " files",
        finder = finders.new_table({
          results = r.diff.files,
          entry_maker = function(f)
            local lnum = f.hunks[1] and math.max(f.hunks[1].new_start, 1) or 1
            return {
              value = f,
              display = string.format(
                "[%s] %-8s +%-4d -%-4d %s",
                f.reviewed and "x" or " ",
                f.status,
                f.added,
                f.deleted,
                f.path
              ),
              ordinal = f.path,
              filename = vim.fs.joinpath(r.root, f.path),
              lnum = lnum,
            }
          end,
        }),
        sorter = conf.file_sorter(opts),
        previewer = conf.grep_previewer(opts),
      })
      :find()
  end)
end

--- The change's commits, reviewed ones checked; <CR> opens one's diff.
function M.commits(opts)
  opts = opts or {}
  local pickers = require("telescope.pickers")
  local finders = require("telescope.finders")
  local previewers = require("telescope.previewers")
  local actions = require("telescope.actions")
  local state = require("telescope.actions.state")
  local conf = require("telescope.config").values
  with_change(function(r)
    pickers
      .new(opts, {
        prompt_title = "gr change #" .. r.change.seq .. " commits",
        finder = finders.new_table({
          results = r.change.reviewed.commits,
          entry_maker = function(c)
            return {
              value = c,
              display = (c.reviewed and "[x] " or "[ ] ") .. c.sha:sub(1, 8) .. " " .. c.subject,
              ordinal = c.sha .. " " .. c.subject,
            }
          end,
        }),
        sorter = conf.generic_sorter(opts),
        previewer = previewers.new_termopen_previewer({
          title = "Commit",
          get_command = function(entry)
            return { "git", "-C", r.root, "show", "--stat", "--patch", entry.value.sha }
          end,
        }),
        attach_mappings = function(bufnr)
          actions.select_default:replace(function()
            local entry = state.get_selected_entry()
            actions.close(bufnr)
            if entry then
              require("gr.diff").open(entry.value.sha)
            end
          end)
          return true
        end,
      })
      :find()
  end)
end

return M
