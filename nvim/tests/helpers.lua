local M = {}

--- Calls fn with a callback and waits for it, returning what it was called with.
function M.await(fn)
  local done, result = false, nil
  fn(function(...)
    done, result = true, { ... }
  end)
  assert(
    vim.wait(10000, function()
      return done
    end, 10),
    "timed out"
  )
  return unpack(result)
end

--- Waits for cond to hold.
function M.wait(cond, what)
  assert(vim.wait(10000, cond, 10), "timed out waiting for " .. (what or "condition"))
end

function M.eq(want, got, what)
  if not vim.deep_equal(want, got) then
    error(string.format("%s:\nwant %s\n got %s", what or "mismatch", vim.inspect(want), vim.inspect(got)), 2)
  end
end

function M.run(dir, cmd)
  local res = vim.system(cmd, { cwd = dir, text = true }):wait()
  assert(res.code == 0, table.concat(cmd, " ") .. ": " .. (res.stderr or ""))
  return vim.trim(res.stdout)
end

--- A repository with a.txt on main, and branch feature, checked out, changing its line 3 and
--- adding b.txt.
function M.repo()
  local dir = vim.fn.tempname()
  vim.fn.mkdir(dir, "p")
  dir = vim.uv.fs_realpath(dir)
  M.run(dir, { "git", "init", "-q" })
  vim.fn.writefile({ "one", "two", "three", "four", "five", "six", "seven", "eight" }, dir .. "/a.txt")
  M.run(dir, { "git", "add", "." })
  M.run(dir, { "git", "commit", "-qm", "root" })
  M.run(dir, { "git", "checkout", "-qb", "feature" })
  vim.fn.writefile({ "one", "two", "THREE", "four", "five", "six", "seven", "eight" }, dir .. "/a.txt")
  vim.fn.writefile({ "new" }, dir .. "/b.txt")
  M.run(dir, { "git", "add", "." })
  M.run(dir, { "git", "commit", "-qm", "change three, add b" })
  return dir
end

function M.gr(dir, args)
  local cmd = { vim.env.GR_BIN or "gr", "-C", dir, "--json" }
  return vim.json.decode(M.run(dir, vim.list_extend(cmd, args)))
end

--- The virtual lines drawn in buf, as text, by row, with times as DATE unless raw.
function M.virt_lines(buf, raw)
  local out = {}
  local ns = require("gr.render").ns
  for _, m in ipairs(vim.api.nvim_buf_get_extmarks(buf, ns, 0, -1, { details = true })) do
    for _, vl in ipairs(m[4].virt_lines or {}) do
      local text = ""
      for _, chunk in ipairs(vl) do
        text = text .. chunk[1]
      end
      -- Times change from run to run.
      if not raw then
        text = text:gsub("%d%d%d%d%-%d%d%-%d%d %d%d:%d%d", "DATE")
      end
      table.insert(out, (m[2] + 1) .. ": " .. text)
    end
  end
  return out
end

return M
