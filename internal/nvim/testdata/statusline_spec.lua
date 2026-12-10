local cairn = require("cairn")
cairn.setup()

local dir = T.tmp .. "/src/api"
vim.fn.mkdir(dir, "p")
T.respond("project which", {
  path = dir .. "/main.go", project = "api", root = dir, rel = "main.go", branch = "task/fix-login",
  task = { id = "T2", slug = "fix-login", title = "Fix login", status = "open", branch = "task/fix-login" },
})
vim.cmd.edit(dir .. "/main.go")
T.eq("", cairn.statusline(), "first call returns at once")
T.wait(function()
  return cairn.statusline() == "fix-login · task/fix-login"
end, "statusline text")
for _ = 1, 10 do
  cairn.statusline()
end
vim.wait(100)
local calls = T.calls_of("project", "which")
T.eq(1, #calls, "one project which for many redraws")
T.eq({ "project", "which", dir, "--json" }, calls[1], "which argv (the buffer's directory)")

-- A write marks it stale: the next redraw refreshes once.
vim.api.nvim_exec_autocmds("BufWritePost", {})
cairn.statusline()
cairn.statusline()
T.wait(function()
  return #T.calls_of("project", "which") == 2
end, "refresh after write")

-- Outside a project, and when cairn fails: empty, and nothing notified.
local other = T.tmp .. "/elsewhere"
vim.fn.mkdir(other, "p")
T.respond("project which", { path = other, project = "", root = "", rel = "", branch = "", task = vim.NIL })
vim.cmd.edit(other .. "/x.txt")
cairn.statusline()
T.wait(function()
  return #T.calls_of("project", "which") == 3
end, "which for the other dir")
vim.wait(100)
T.eq("", cairn.statusline(), "outside a project")
T.respond("project which", nil, 2, "boom")
vim.api.nvim_exec_autocmds("FocusGained", {})
cairn.statusline()
T.wait(function()
  return #T.calls_of("project", "which") == 4
end, "which after focus")
vim.wait(100)
T.eq("", cairn.statusline(), "error leaves it empty")
T.eq(0, #T.notes, "the statusline never notifies")
