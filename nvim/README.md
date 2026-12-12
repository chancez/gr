# gr.nvim

Comment on a gr change from the buffers of its files, and see its threads there, your drafts
included. The plugin runs the `gr` CLI, so the TUI, agents, and Neovim share one review.

Needs Neovim 0.11 or newer and a `gr` with `gr diff`. The diff view uses
[codediff.nvim](https://github.com/esmuellert/codediff.nvim) when it is installed, and Neovim's diff
mode otherwise.

## Install

The plugin lives in this repository's `nvim` directory. No keys are mapped; `keys` below is
lazy.nvim's field, beside `opts`, which goes to `setup()`. With lazy.nvim, from a clone:

```lua
{
  dir = "~/projects/gr/nvim",
  -- The module opts goes to, which lazy.nvim cannot tell from a directory named nvim.
  main = "gr",
  opts = {},
  keys = {
    { "<leader>gc", ":Gr comment<cr>", mode = { "n", "x" }, desc = "gr: comment on the line or selection" },
    { "<leader>gC", "<cmd>Gr comment file<cr>", desc = "gr: comment on the file" },
    { "<leader>gt", "<cmd>Gr thread<cr>", desc = "gr: show the thread here" },
    { "<leader>gr", "<cmd>Gr reply<cr>", desc = "gr: reply to the thread here" },
    { "<leader>gR", "<cmd>Gr resolve<cr>", desc = "gr: resolve the thread here" },
    { "<leader>ga", "<cmd>Gr address<cr>", desc = "gr: mark the thread here addressed" },
    { "<leader>gf", "<cmd>Gr fold<cr>", desc = "gr: fold the thread here, or unfold it" },
    { "<leader>ge", "<cmd>Gr expand<cr>", desc = "gr: show all of the thread here, or less" },
    { "<leader>gT", "<cmd>Gr threads<cr>", desc = "gr: unresolved threads to quickfix" },
    { "<leader>gh", "<cmd>Gr toggle<cr>", desc = "gr: show or hide comments" },
    { "<leader>gw", "<cmd>Gr wrap<cr>", desc = "gr: wrap comments, or not" },
    { "<leader>gx", "<cmd>Gr show<cr>", desc = "gr: show unresolved, all, or resolved threads" },
    { "<leader>gd", "<cmd>Gr diff<cr>", desc = "gr: the change's diff" },
    { "<leader>gm", "<cmd>Gr mark<cr>", desc = "gr: mark the file reviewed" },
    { "<leader>gS", "<cmd>Gr submit<cr>", desc = "gr: submit the review" },
    { "]t", "<cmd>Gr next<cr>", desc = "gr: next thread" },
    { "[t", "<cmd>Gr prev<cr>", desc = "gr: previous thread" },
  },
  -- Load at startup, so files show their threads without a :Gr first.
  lazy = false,
}
```

Or from GitHub, adding the directory to the runtimepath, with the same `keys`:

```lua
{
  "chancez/gr",
  config = function(plugin, opts)
    vim.opt.rtp:append(plugin.dir .. "/nvim")
    require("gr").setup(opts)
  end,
  opts = {},
  keys = {
    -- as above
  },
  lazy = false,
}
```

`:Gr comment` uses `:`, not `<cmd>`, so in visual mode it gets the selected range.

## Use

`:Gr` alone lists every command to pick from.

The change is the current branch's, as for `gr` itself. `:Gr change 4` follows change 4 in its
place, and `:Gr change` the branch's again.

| Command | Does |
| --- | --- |
| `:Gr comment` | comment on the line, or `:'<,'>Gr comment` the lines |
| `:Gr comment file`, `:Gr comment change` | comment on the whole file, or the change |
| `:Gr thread [N]` | show the thread at the cursor, or #N, with keys to act on it |
| `:Gr reply`, `resolve`, `address`, `reopen` `[N]` | act on the thread at the cursor, or #N |
| `:Gr threads [filter]` | the change's threads in the quickfix list, those `:Gr show` shows unless a filter is given |
| `:Gr next`, `:Gr prev` | go to the next or previous thread in the buffer |
| `:Gr toggle` | show or hide comments under their lines; signs stay |
| `:Gr wrap` | wrap comments under their lines to the window, or not |
| `:Gr show [unresolved\|open\|addressed\|resolved\|all]` | which threads buffers show and lists list; alone, unresolved, all, and resolved in turn |
| `:Gr fold [N]`, `:Gr expand [N]` | fold the thread at the cursor, or #N, to its header; show all of its comments |
| `:Gr submit [comment\|approve\|request-changes]` | submit your draft review, with a summary; the verdicts offered include each without one |
| `:Gr submit! [verdict]` | submit it without a summary, as the TUI's `A`, `R`, and `C` |
| `:Gr discard` | discard your draft review |
| `:Gr diff [commit]` | the change's diff in a new tab, or a commit's |
| `:Gr commits` | pick one of the change's commits to diff |
| `:Gr files` | the change's files in the quickfix list, reviewed ones checked |
| `:Gr mark`, `:Gr unmark` | mark the file reviewed, in the commit a diff view shows or the whole diff |
| `:Gr refresh` | reload the change's threads |
| `:Gr tui` | open gr's TUI in a new tab |

`:Gr thread` opens the thread at the cursor in a float, with all of it and keys to act on it.

With `'mouse'` on, threads take clicks: the header's chevron folds a thread, its buttons reply,
resolve or reopen, address, open, and copy, edit, or delete a comment, and `... more lines` shows
the rest. With `mouse = false`, the buttons go too, unless `buttons` says otherwise. Buttons light
under the mouse, which needs `'mousemoveevent'`, set unless `hover = false`.

A right-click puts gr's entries first in Neovim's menu, for what was clicked: the thread, to
reply, resolve, address, open, fold, or show all of it; the comment, to copy, edit, or delete;
the lines and the file, to comment on or mark reviewed; and the change, to comment on, list its
threads, diff, or submit. `menu = false` leaves them out.

A comment goes on the change's whole diff, or in a commit's diff view, on the commit. The comment
box opens under the lines it is on, or above them when there is no room under, and highlights
them while it is open. In the comment box, `<C-s>` adds it to your draft
review and `<M-s>` publishes it now, as the TUI's `ctrl+s` and `alt+s` do; `q` or `<Esc>` in
normal mode cancels, asking first when it holds something. A box closed any other way, as by
`:q`, keeps what it holds for the next comment on the same lines.

In a thread, `r` replies, in a box under the thread, `x` resolves or reopens, `a` marks it
addressed, and `e` and `D` edit and delete the comment under the cursor. Both floats have their
keys as buttons along their top to click.

### Lines

gr anchors a comment to the lines of the change's head. The buffer is the file as it is now, so
the plugin maps its lines onto the committed file: lines moved by edits above them map, and
lines that have changed since the last commit are refused. Lines must also be in a hunk of the
change's diff, changed or near a change, as on GitHub.

Threads are drawn the same way, mapped from the revision or commit they were made on, so they
follow the code as it moves. A thread whose lines changed is drawn where they were. Outdated
threads are drawn too, and threads on removed lines go where those lines were.

### Diff view

`:Gr diff` opens the change's whole diff: its base on the left, and on the right the file as it is
in the worktree, the real buffer, so LSP, treesitter, and edits work there. `:Gr diff <commit>` and
`:Gr commits` open a commit's diff against its parent, both sides as committed. Comments on the left
go on the old side, as on a removed line. Each side shows the threads on it; a commit's view shows
the commit's alone.

In the view's buffers, `<localleader>c` comments on the line or selection, `<localleader>C` on the
file, `<localleader>t` shows the thread at the cursor, `]t` and `[t` go to the next and previous
thread, `<localleader>m` marks the file reviewed and goes to the next, and `<localleader>s`
submits. codediff's own keys go between files, `]f` and `[f`, as they do in the native view. The
`:Gr` commands work there as anywhere.

Comments under lines push the two sides out of line with each other, as codediff and diff mode
do not count virtual lines. `:Gr toggle` lines them up again.

### Telescope

With [telescope.nvim](https://github.com/nvim-telescope/telescope.nvim), `:Telescope gr threads`,
`files`, and `commits` pick from the change's threads, files, and commits, with a preview. In
threads, `<CR>` goes to one, `<C-o>` opens it in a float, `<C-r>` replies, and `<C-x>` resolves or
reopens it; in commits, `<CR>` opens one's diff. `picker = "telescope"` makes `:Gr threads`,
`:Gr files`, and `:Gr commits` open them too.

`require("gr").status()` is a statusline component: the change and its open and addressed
threads.

## Config

The defaults:

```lua
require("gr").setup({
  cmd = "gr",
  -- Act as this author, "Name <email>" or a bare name; unset, git's user.name and user.email.
  author = nil,
  -- Comments under their lines; :Gr toggle flips it.
  inline = true,
  -- Which threads buffers show and lists list: "unresolved", "open", "addressed", "resolved",
  -- or "all"; :Gr show changes it.
  show = "unresolved",
  show_outdated = true,
  -- Draw comments inline as a block on GrThread's background, a line apart from the code.
  box = true,
  -- And a border around it, with the thread's buttons in its bottom edge, as the TUI's.
  border = true,
  -- The widest a box gets past its indent when comments wrap.
  box_width = 100,
  -- Wrap comments inline to the window's width, at least 30 columns; :Gr wrap flips it.
  wrap = true,
  -- Color the line numbers of a thread's lines by its state.
  number_hl = true,
  -- Act on clicks on a thread's comments.
  mouse = true,
  -- gr's entries in the right-click menu.
  menu = true,
  -- Buttons on threads: true, false, or nil to follow mouse.
  buttons = nil,
  -- Light the button under the mouse; sets 'mousemoveevent'.
  hover = true,
  -- Body lines per comment inline, wrapped; :Gr thread shows the rest.
  max_lines = 10,
  -- Seconds before entering a buffer reloads threads. Writes and focusing Neovim always do.
  refresh_interval = 10,
  -- Where :Gr threads, files, and commits list: "quickfix" or "telescope".
  picker = "quickfix",
  diff = {
    -- "codediff", "native", or "auto": codediff when it is installed.
    backend = "auto",
    -- Keys in the view's buffers; false for none.
    keys = {
      comment = "<localleader>c",
      comment_file = "<localleader>C",
      thread = "<localleader>t",
      mark_next = "<localleader>m",
      submit = "<localleader>s",
      next_thread = "]t",
      prev_thread = "[t",
    },
  },
  -- Symbols for thread states: "ascii", "unicode", "nerd" for Nerd Font icons, or "auto":
  -- GR_GLYPHS when set, as for the TUI, then nerd when vim.g.have_nerd_font is set or
  -- nvim-web-devicons or mini.icons is installed, else unicode. The TUI's symbols.
  glyphs = "auto",
  -- Sign text by state, over the glyphs': open, addressed, resolved, draft. false for no signs.
  signs = {},
  float = { width = 80, border = "rounded" },
})
```

Highlights, linked by default: `GrOpen`, `GrAddressed`, `GrResolved`, `GrDraft`, `GrOutdated`,
`GrAuthor`, `GrBody` for comments' text, `GrCode` for text in backquotes, `GrThread` for their background, `GrMuted`, `GrButton` (and `GrButtonKey` for its key), `GrButtonHover`, `GrButtonActive`,
and `GrComposing` for the lines the comment box is on. Set one to change it, as
`vim.api.nvim_set_hl(0, "GrBody", { link = "NormalFloat" })`.

## Tests

`mise run test-nvim` runs `nvim/tests` headless against `bin/gr`, in throwaway repositories with
their own database. codediff's specs run when `CODEDIFF_DIR` names a checkout of it, and
Telescope's when `TELESCOPE_DIR` and `PLENARY_DIR` do, by default lazy.nvim's.
