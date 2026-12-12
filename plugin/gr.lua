if vim.g.loaded_gr then
  return
end
vim.g.loaded_gr = true

-- :Gr runs before setup, and setup runs with the defaults unless the config calls it first.
vim.api.nvim_create_user_command("Gr", function(opts)
  require("gr").command(opts)
end, {
  nargs = "*",
  range = true,
  bang = true,
  desc = "gr code review",
  complete = function(arglead, cmdline)
    return require("gr").complete(arglead, cmdline)
  end,
})

vim.schedule(function()
  local gr = require("gr")
  if not gr.configured then
    gr.setup()
  end
end)
