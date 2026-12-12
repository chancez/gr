-- Mapping line numbers between two versions of a file, as a committed file and the buffer showing it
-- with edits of its own.
local M = {}

local function join(lines)
  if #lines == 0 then
    return ""
  end
  return table.concat(lines, "\n") .. "\n"
end

--- A function mapping line numbers of a to b. It returns the line in b and whether it is the same
--- line: for a line a changed, the line nearest where it went instead, and false.
---@param a string[]
---@param b string[]
---@return fun(line: integer): integer, boolean
function M.mapper(a, b)
  local hunks = vim.diff(join(a), join(b), { result_type = "indices" }) --[[@as integer[][] ]]
  return function(line)
    local offset = 0
    for _, h in ipairs(hunks) do
      local start_a, count_a, start_b, count_b = h[1], h[2], h[3], h[4]
      if count_a == 0 then
        -- Lines inserted after start_a.
        if line <= start_a then
          break
        end
      else
        if line < start_a then
          break
        end
        if line < start_a + count_a then
          -- Where it was replaced, or for a deleted line, the line before.
          return math.max(start_b, 1), false
        end
      end
      offset = offset + count_b - count_a
    end
    return math.max(line + offset, 1), true
  end
end

--- Maps lines first to last of a onto b, when none of them changed in between.
---@return integer?, integer?
function M.range(map, first, last)
  local from, same = map(first)
  if not same then
    return nil
  end
  for l = first + 1, last do
    local to, ok = map(l)
    if not ok or to ~= from + (l - first) then
      return nil
    end
  end
  return from, from + (last - first)
end

return M
