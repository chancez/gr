local h = require("helpers")
local config = require("gr.config")

local T = {}

T["signs come from the glyph set, under any of their own"] = function()
  local saved = vim.deepcopy(config.options)
  local ok, err = pcall(function()
    config.options.glyphs = "nerd"
    config.options.signs = { resolved = "R" }
    h.eq({ "\u{F10C}", "\u{F040}", "R" }, { config.sign("open"), config.sign("draft"), config.sign("resolved") })
    config.options.glyphs = "unicode"
    h.eq("\u{25CB}", config.sign("open"))
    config.options.signs = false
    h.eq(nil, config.sign("open"))
    -- auto follows GR_GLYPHS, as the TUI does.
    config.options.glyphs, config.options.signs = "auto", {}
    vim.env.GR_GLYPHS = "ascii"
    h.eq("o", config.sign("open"))
  end)
  vim.env.GR_GLYPHS = nil
  config.options = saved
  assert(ok, err)
end

T["buttons follow mouse unless set"] = function()
  local saved = vim.deepcopy(config.options)
  local seen = {}
  for _, c in ipairs({ { nil, true }, { nil, false }, { true, false }, { false, true } }) do
    config.options.buttons, config.options.mouse = c[1], c[2]
    table.insert(seen, config.show_buttons())
  end
  config.options = saved
  h.eq({ true, false, true, false }, seen)
end

return T
