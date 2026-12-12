-- :Telescope gr threads, files, and commits.
local pickers = require("gr.telescope")

return require("telescope").register_extension({
  exports = {
    gr = pickers.threads,
    threads = pickers.threads,
    files = pickers.files,
    commits = pickers.commits,
  },
})
