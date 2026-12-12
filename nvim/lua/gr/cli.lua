-- Running gr and git.
local config = require("gr.config")

local M = {}

--- The error gr printed, without its "gr: " prefix.
local function errmsg(res)
  local msg = vim.trim(res.stderr or "")
  if msg == "" then
    msg = "exit " .. res.code
  end
  return (msg:gsub("^gr: ", ""):gsub("\ngr: ", "\n"))
end

--- Runs gr in root with args and --json, calling cb(err, decoded) on the main loop.
---@param root string
---@param args string[]
---@param opts? { stdin?: string }
---@param cb fun(err?: string, out?: any)
function M.gr(root, args, opts, cb)
  local o = config.options
  local cmd = { o.cmd, "-C", root }
  if o.author then
    vim.list_extend(cmd, { "--author", o.author })
  end
  vim.list_extend(cmd, args)
  table.insert(cmd, "--json")
  local ok, err = pcall(vim.system, cmd, { text = true, stdin = opts and opts.stdin }, function(res)
    vim.schedule(function()
      if res.code ~= 0 then
        return cb(errmsg(res))
      end
      local out = vim.trim(res.stdout or "")
      if out == "" then
        return cb(nil, nil)
      end
      local decoded, value = pcall(vim.json.decode, out, { luanil = { object = true, array = true } })
      if not decoded then
        return cb("gr printed invalid JSON: " .. value)
      end
      cb(nil, value)
    end)
  end)
  if not ok then
    vim.schedule(function()
      cb(tostring(err))
    end)
  end
end

--- Runs git in root, calling cb(err, stdout) on the main loop.
---@param root string
---@param args string[]
---@param cb fun(err?: string, out?: string)
function M.git(root, args, cb)
  vim.system(vim.list_extend({ "git", "-C", root }, args), { text = true }, function(res)
    vim.schedule(function()
      if res.code ~= 0 then
        return cb(vim.trim(res.stderr or ""))
      end
      cb(nil, res.stdout)
    end)
  end)
end

local blobs = {}

--- Whether path at rev is cached, so file_at calls back at once.
function M.cached(root, rev, path)
  return blobs[root .. "\0" .. rev .. "\0" .. path] ~= nil
end

--- The lines of path at rev, from a cache, as {} when it is not there. rev is a full sha, so the
--- content never changes.
---@param cb fun(lines: string[])
function M.file_at(root, rev, path, cb)
  local key = root .. "\0" .. rev .. "\0" .. path
  if blobs[key] then
    return cb(blobs[key])
  end
  M.git(root, { "cat-file", "blob", rev .. ":" .. path }, function(err, out)
    local lines = {}
    if not err then
      lines = vim.split(out, "\n", { plain = true })
      if lines[#lines] == "" then
        table.remove(lines)
      end
    end
    blobs[key] = lines
    cb(lines)
  end)
end

return M
