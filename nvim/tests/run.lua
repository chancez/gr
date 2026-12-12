-- Runs the specs in this directory: nvim --headless -u NONE -l nvim/tests/run.lua [name filter]
-- GR_BIN is the gr to test, by default the one on PATH.
local here = vim.fs.dirname(vim.fs.abspath(debug.getinfo(1, "S").source:sub(2)))
-- The plugin is the repository's root, two up from here.
vim.opt.rtp:prepend(vim.fs.dirname(vim.fs.dirname(here)))
package.path = here .. "/?.lua;" .. package.path

-- Never the user's git config, database, or gr config; and gr must not take this for an agent.
local tmp = vim.fn.tempname()
vim.fn.mkdir(tmp, "p")
local gitconfig = tmp .. "/gitconfig"
vim.fn.writefile(
  { "[user]", "  name = Tester", "  email = t@example.com", "[init]", "  defaultBranch = main" },
  gitconfig
)
vim.env.GIT_CONFIG_GLOBAL = gitconfig
vim.env.GIT_CONFIG_NOSYSTEM = "1"
vim.env.GR_DB = tmp .. "/gr.db"
vim.env.GR_CONFIG = tmp .. "/config.toml"
vim.env.XDG_STATE_HOME = tmp .. "/state"
vim.env.CLAUDECODE = nil
vim.env.GR_AUTHOR = nil

-- codediff.nvim, for its specs, from CODEDIFF_DIR.
if vim.env.CODEDIFF_DIR then
  vim.opt.rtp:prepend(vim.env.CODEDIFF_DIR)
  vim.cmd.runtime("plugin/codediff.lua")
  require("codediff").setup({})
end

-- telescope.nvim and plenary.nvim, for its specs, from TELESCOPE_DIR and PLENARY_DIR.
if vim.env.TELESCOPE_DIR and vim.env.PLENARY_DIR then
  vim.opt.rtp:prepend(vim.env.PLENARY_DIR)
  vim.opt.rtp:prepend(vim.env.TELESCOPE_DIR)
  require("telescope").setup({})
end

-- Messages the plugin shows are not the test output.
vim.notify = function() end

vim.cmd.runtime("plugin/gr.lua")
require("gr").setup({
  cmd = vim.env.GR_BIN or "gr",
  refresh_interval = 0,
  glyphs = "ascii",
  buttons = false,
  box = false,
})

local filter = _G.arg[1]
local failed, ran = 0, 0
for _, file in ipairs(vim.fn.glob(here .. "/*_spec.lua", false, true)) do
  local name = vim.fs.basename(file):gsub("%.lua$", "")
  local spec = dofile(file)
  local names = vim.tbl_keys(spec)
  table.sort(names)
  for _, test in ipairs(names) do
    local full = name .. ": " .. test
    if not filter or full:find(filter, 1, true) then
      ran = ran + 1
      local ok, err = xpcall(spec[test], debug.traceback)
      -- Each test starts with no buffers or loaded repositories.
      vim.cmd("silent! tabonly!")
      vim.cmd("silent! only!")
      vim.cmd("silent! %bwipeout!")
      require("gr.repo").repos = {}
      require("gr.where").sessions = {}
      if ok then
        io.stdout:write("ok   ", full, "\n")
      else
        failed = failed + 1
        io.stdout:write("FAIL ", full, "\n", err, "\n")
      end
    end
  end
end
io.stdout:write(string.format("%d passed, %d failed\n", ran - failed, failed))
vim.fn.delete(tmp, "rf")
os.exit(failed == 0 and 0 or 1)
