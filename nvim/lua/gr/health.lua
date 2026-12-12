local M = {}

function M.check()
  local health = vim.health
  health.start("gr")
  if vim.fn.has("nvim-0.11") == 1 then
    health.ok("Neovim " .. tostring(vim.version()))
  else
    health.error("Neovim 0.11 or newer is needed")
  end
  local cmd = require("gr.config").options.cmd
  if vim.fn.executable(cmd) ~= 1 then
    return health.error(cmd .. " is not on PATH", { "Install gr, or set cmd in setup()" })
  end
  local res = vim.system({ cmd, "--version" }, { text = true }):wait()
  health.ok(vim.trim(res.stdout or ""))
  local help = vim.system({ cmd, "diff", "--help" }, { text = true }):wait()
  if help.code ~= 0 or not help.stdout:find("hunks") then
    health.error(cmd .. " has no diff command", { "Update gr: the plugin needs gr diff" })
  else
    health.ok("gr diff")
  end
  local root = vim.fs.root(vim.fn.getcwd(), ".git")
  local r = root and require("gr.repo").repos[vim.uv.fs_realpath(root) or root]
  if r and r.change then
    health.info(string.format("following change #%d in %s", r.change.seq, r.root))
  end
end

return M
