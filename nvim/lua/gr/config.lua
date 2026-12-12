local M = {}

---@class gr.Config
M.defaults = {
  -- The gr binary.
  cmd = "gr",
  -- Act as this author, "Name <email>" or a bare name. Unset, gr uses git's user.name and user.email.
  author = nil,
  -- Show threads as virtual lines under the lines they are on. :Gr toggle flips it.
  inline = true,
  -- Which threads to show in buffers, and to list by default: "unresolved", "open", "addressed",
  -- "resolved", or "all". :Gr show changes it.
  show = "unresolved",
  -- Show outdated threads in buffers, near where their lines were.
  show_outdated = true,
  -- Draw comments shown inline as a block on GrThread's background, a line apart from the code.
  box = true,
  -- And around the block, a border with the thread's buttons in its bottom edge, as the TUI's.
  border = true,
  -- The widest a thread's box gets past its indent, in columns, when comments wrap.
  box_width = 100,
  -- Wrap comments shown inline to the window's width. :Gr wrap flips it.
  wrap = true,
  -- Color the line numbers of a thread's lines by its state: the lines :Gr thread and the like
  -- act on, as does the line under the comments.
  number_hl = true,
  -- Clicks on a thread's comments: its header folds it, its buttons reply, resolve or reopen, and
  -- open it in a float, "... more lines" shows them all, and a comment opens it. Needs 'mouse'.
  mouse = true,
  -- Draw buttons on threads under their lines: true, false, or nil to follow mouse, as buttons
  -- nothing clicks are no use.
  buttons = nil,
  -- gr's entries in the right-click menu, for the thread, comment, lines, file, and change clicked.
  menu = true,
  -- Light a button the mouse is over. Sets 'mousemoveevent', which this needs.
  hover = true,
  -- Body lines shown per comment inline, after wrapping; the rest is in :Gr thread.
  max_lines = 10,
  -- Seconds before entering a buffer reloads the repository's threads. Writes through the plugin
  -- and focusing Neovim always reload.
  refresh_interval = 10,
  -- The symbols signs and headers are drawn with: "ascii", "unicode", "nerd" for Nerd Font icons,
  -- or "auto": GR_GLYPHS when set, as for the TUI, then nerd when vim.g.have_nerd_font is set or
  -- nvim-web-devicons or mini.icons is installed, else unicode.
  glyphs = "auto",
  -- Sign column text by state, over the glyphs' own, or false for no signs.
  signs = {},
  -- What :Gr threads, files, and commits list in: "quickfix", the quickfix list and vim.ui.select,
  -- or "telescope", its pickers, as :Telescope gr threads and the like.
  picker = "quickfix",
  -- :Gr diff, the change's or a commit's diff in a tab of its own.
  diff = {
    -- "codediff" for codediff.nvim, "native" for Neovim's diff mode, "auto" for codediff when
    -- it is installed.
    backend = "auto",
    -- Keys in the view's buffers, false for none. In the native view, ]f and [f go to the next and
    -- previous file, as codediff's do.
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
  -- Floating windows.
  float = { width = 80, border = "rounded" },
}

-- The TUI's symbols for thread states, at the same code points.
M.glyph_sets = {
  ascii = {
    open = "o",
    addressed = "@",
    resolved = "x",
    draft = "*",
    range = "|",
    range_end = "`",
    unfolded = "v",
    folded = ">",
    border = { tl = "+", tr = "+", bl = "+", br = "+", h = "-", v = "|" },
  },
  unicode = {
    open = "\u{25CB}", -- white circle
    addressed = "\u{25CE}", -- bullseye
    resolved = "\u{2713}", -- check mark
    draft = "\u{2022}", -- bullet
    range = "\u{2502}", -- box drawings light vertical
    range_end = "\u{2570}", -- box drawings light arc up and right
    unfolded = "\u{25BC}", -- black down-pointing triangle
    folded = "\u{25B6}", -- black right-pointing triangle
    border = { tl = "\u{256D}", tr = "\u{256E}", bl = "\u{2570}", br = "\u{256F}", h = "\u{2500}", v = "\u{2502}" },
    -- Buttons' icons.
    buttons = {
      reply = "\u{21A9}", -- leftwards arrow with hook
      resolve = "\u{2713}",
      reopen = "\u{21BA}", -- anticlockwise open circle arrow
      address = "\u{25CE}",
      edit = "\u{270E}", -- lower right pencil
      copy = "\u{2398}", -- next page
      delete = "\u{2717}", -- ballot x
      open = "\u{2197}", -- north east arrow
      save = "\u{2713}",
      cancel = "\u{2717}",
      publish = "\u{2197}",
      close = "\u{00D7}", -- multiplication sign
    },
  },
  -- Font Awesome's, where Nerd Fonts keeps them.
  nerd = {
    open = "\u{F10C}", -- circle-o
    addressed = "\u{F192}", -- dot-circle-o
    resolved = "\u{F058}", -- check-circle
    draft = "\u{F040}", -- pencil
    range = "\u{2502}",
    range_end = "\u{2570}",
    unfolded = "\u{25BC}",
    folded = "\u{25B6}",
    border = { tl = "\u{256D}", tr = "\u{256E}", bl = "\u{2570}", br = "\u{256F}", h = "\u{2500}", v = "\u{2502}" },
    buttons = {
      reply = "\u{F112}", -- reply
      resolve = "\u{F00C}", -- check
      reopen = "\u{F0E2}", -- undo
      address = "\u{F192}",
      edit = "\u{F040}",
      copy = "\u{F0C5}", -- files-o
      delete = "\u{F1F8}", -- trash
      open = "\u{F08E}", -- external-link
      save = "\u{F0C7}", -- floppy-o
      cancel = "\u{F00D}", -- times
      publish = "\u{F075}", -- comment
      close = "\u{00D7}",
    },
  },
}

local function has_icons()
  return vim.g.have_nerd_font or pcall(require, "nvim-web-devicons") or pcall(require, "mini.icons")
end

--- The glyph set in use, by state.
function M.glyphs()
  local name = M.options.glyphs
  if name == "auto" then
    name = vim.env.GR_GLYPHS
    if not M.glyph_sets[name or ""] then
      name = has_icons() and "nerd" or "unicode"
    end
  end
  return M.glyph_sets[name] or M.glyph_sets.unicode
end

--- A button's text, as the TUI draws one: its icon, when the glyphs have one, and label, padded.
function M.button(label, icon)
  local glyph = icon and (M.glyphs().buttons or {})[icon]
  return " " .. (glyph and (glyph .. " ") or "") .. label .. " "
end

--- Whether threads under their lines get buttons: the buttons option, or with it unset, mouse.
function M.show_buttons()
  if M.options.buttons == nil then
    return M.options.mouse
  end
  return M.options.buttons
end

--- The sign text for a state, or nil for none.
function M.sign(state)
  local signs = M.options.signs
  if signs == false then
    return nil
  end
  return signs[state] or M.glyphs()[state]
end

---@type gr.Config
M.options = vim.deepcopy(M.defaults)

function M.setup(opts)
  M.options = vim.tbl_deep_extend("force", vim.deepcopy(M.defaults), opts or {})
end

return M
