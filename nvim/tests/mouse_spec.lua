local h = require("helpers")
local config = require("gr.config")
local gr = require("gr")
local render = require("gr.render")

local T = {}

--- Clicks at 1-based screen row and text column col of the current window. Headless, mouse input
--- does not reach vim.on_key, so this does what the plugin's on_key does with it.
local function click(row, col)
  local info = vim.fn.getwininfo(vim.api.nvim_get_current_win())[1]
  vim.api.nvim_input_mouse("left", "press", "", 0, row - 1, info.textoff + col - 1)
  vim.api.nvim_input_mouse("left", "release", "", 0, row - 1, info.textoff + col - 1)
  h.wait(function()
    return vim.fn.getmousepos().screenrow == row
  end, "the mouse at row " .. row)
  gr.click()
end

local function drawn(buf, lines)
  h.wait(function()
    return #h.virt_lines(buf) == lines
  end, lines .. " virtual lines")
end

T["clicks on a thread fold it, expand it, and resolve it"] = function()
  vim.o.mouse = "a"
  config.options.buttons = true
  config.options.max_lines = 1
  local ok, err = pcall(function()
    local dir = h.repo()
    vim.cmd.edit(dir .. "/a.txt")
    local buf = vim.api.nvim_get_current_buf()
    h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "First.\nSecond." })
    gr.refresh(dir, function() end)
    drawn(buf, 4)
    -- The author's own comment has buttons to edit and delete it.
    h.eq({
      "3: v o #1 open  reply   resolve   open ",
      "3: | Tester  DATE  copy   edit   delete ",
      "3: |   First.",
      "3: |   ... 1 more lines",
    }, h.virt_lines(buf))
    vim.cmd.redraw()
    -- Line 3's virtual lines are the rows under it.
    local row = vim.fn.screenpos(0, 3, 1).row

    click(row + 4, 6)
    h.wait(function()
      return h.virt_lines(buf)[4] == "3: |   Second."
    end, "expanded")

    -- A click on a comment's text does nothing, so the mouse selects and moves as ever.
    local wins = #vim.api.nvim_list_wins()
    click(row + 3, 4)
    vim.wait(200)
    h.eq(wins, #vim.api.nvim_list_wins(), "no float opened")

    -- copy yanks its text.
    vim.cmd.redraw()
    local raw = h.virt_lines(buf, true)[2]:sub(#"3: " + 1)
    click(row + 2, raw:find(" copy ", 1, true) + 2)
    h.wait(function()
      return vim.fn.getreg('"') == "First.\nSecond."
    end, "the comment yanked")

    -- edit opens the comment in a box.
    vim.cmd.redraw()
    local author = h.virt_lines(buf, true)[2]:sub(#"3: " + 1)
    click(row + 2, author:find(" edit ", 1, true) + 2)
    h.wait(function()
      local win = vim.api.nvim_get_current_win()
      return vim.api.nvim_win_get_config(win).relative ~= ""
        and vim.api.nvim_buf_get_lines(0, 0, -1, false)[1] == "First."
    end, "the comment in a box")
    -- At the end of the comment, to go on writing.
    h.eq(vim.api.nvim_buf_line_count(0), vim.api.nvim_win_get_cursor(0)[1])
    vim.cmd.stopinsert()
    vim.api.nvim_win_close(0, true)

    vim.cmd.redraw()
    click(row + 1, 1)
    drawn(buf, 1)
    h.eq({ "3: > o #1 open (1 comment)  reply   resolve   open " }, h.virt_lines(buf))

    vim.cmd.redraw()
    local header = h.virt_lines(buf)[1]:sub(#"3: " + 1)
    click(row + 1, header:find(" resolve ", 1, true) + 2)
    h.wait(function()
      return h.gr(dir, { "thread", "1" }).state == "resolved"
    end, "resolved")
  end)
  config.options.buttons, config.options.max_lines, vim.o.mouse = false, 10, ""
  render.views = {}
  assert(ok, err)
end

--- The highlight of the chunk text in buf's virtual lines.
local function chunk_hl(buf, text)
  for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, render.ns, 0, -1, { details = true })) do
    for _, line in ipairs(m[4].virt_lines or {}) do
      for _, chunk in ipairs(line) do
        if chunk[1] == text then
          return chunk[2]
        end
      end
    end
  end
end

T["a button lights under the mouse, and flashes when clicked"] = function()
  vim.o.mouse = "a"
  config.options.buttons = true
  local ok, err = pcall(function()
    local dir = h.repo()
    vim.cmd.edit(dir .. "/a.txt")
    local buf = vim.api.nvim_get_current_buf()
    h.gr(dir, { "comment", "--publish", "-p", "a.txt", "-l", "3", "-m", "Hm." })
    gr.refresh(dir, function() end)
    drawn(buf, 3)
    vim.cmd.redraw()
    local row = vim.fn.screenpos(0, 3, 1).row
    local header = h.virt_lines(buf)[1]:sub(#"3: " + 1)
    local col = header:find(" resolve ", 1, true) + 2
    local info = vim.fn.getwininfo(vim.api.nvim_get_current_win())[1]
    local function move(r, c)
      vim.api.nvim_input_mouse("move", "", "", 0, r - 1, info.textoff + c - 1)
      h.wait(function()
        return vim.fn.getmousepos().screenrow == r
      end, "the mouse at row " .. r)
    end

    move(row + 1, col)
    gr.hover()
    h.eq({ "GrButtonHover", "GrButton" }, { chunk_hl(buf, " resolve "), chunk_hl(buf, " reply ") })
    move(row + 3, 1)
    gr.hover()
    h.eq("GrButton", chunk_hl(buf, " resolve "))

    move(row + 1, col)
    gr.hover()
    gr.click()
    h.eq("GrButtonActive", chunk_hl(buf, " resolve "))
    h.wait(function()
      return h.gr(dir, { "thread", "1" }).state == "resolved"
    end, "resolved")
  end)
  config.options.buttons, vim.o.mouse = false, ""
  assert(ok, err)
end

return T
