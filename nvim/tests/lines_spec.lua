local h = require("helpers")
local lines = require("gr.lines")

local T = {}

local function all(map, n)
  local out = {}
  for l = 1, n do
    local to, same = map(l)
    table.insert(out, { to, same })
  end
  return out
end

T["maps around an insertion and a change"] = function()
  local map = lines.mapper({ "a", "b", "c", "d" }, { "x", "a", "B", "c", "d" })
  h.eq({ { 2, true }, { 3, false }, { 4, true }, { 5, true } }, all(map, 4))
end

T["maps deleted lines to the line before"] = function()
  local map = lines.mapper({ "a", "b", "c", "d" }, { "a", "d" })
  h.eq({ { 1, true }, { 1, false }, { 1, false }, { 2, true } }, all(map, 4))
end

T["maps a range only when none of it changed"] = function()
  local map = lines.mapper({ "a", "b", "c", "d" }, { "x", "a", "B", "c", "d" })
  h.eq({ 4, 5 }, { lines.range(map, 3, 4) })
  h.eq({}, { lines.range(map, 2, 3) })
end

return T
