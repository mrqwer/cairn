local cairn = require("cairn")
cairn.setup()

local dir = T.tmp .. "/src/api"
vim.fn.mkdir(dir, "p")
T.respond("project which", { path = dir .. "/x.go", project = "api", root = dir, rel = "x.go", branch = "main", task = vim.NIL })
T.respond("sync --plan", "+ session api\n+ window api/main\n")
T.respond("sync api", "created session api\n")
vim.cmd.edit(dir .. "/x.go")

local function scratch(name)
  local b = vim.fn.bufnr(name)
  return b > 0 and vim.api.nvim_buf_get_lines(b, 0, -1, false) or nil
end

vim.cmd("Cairn plan")
T.wait(function()
  return scratch("cairn://plan/api") ~= nil
end, "plan buffer")
T.eq({ "+ session api", "+ window api/main" }, scratch("cairn://plan/api"), "plan output")
T.eq({ "sync", "--plan", "--", "api" }, T.calls_of("sync", "--plan")[1], "plan argv")
T.eq("nofile", vim.bo[vim.fn.bufnr("cairn://plan/api")].buftype, "scratch buffer")

-- apply runs in a terminal buffer, without the timeout of read-only queries.
vim.cmd("wincmd p")
cairn.setup({ timeout = 100 })
T.respond("sync api", "created session api\n", nil, nil, 0.5)
cairn.apply()
local apply = { "sync", "--", "api" }
T.wait(function()
  local text = T.term_text(apply)
  return text and text:find("created session api", 1, true)
end, "apply output in a terminal buffer")
T.eq({ apply }, T.calls_of("sync", "--"), "apply argv, never --prune")
T.eq(0, #T.notes, "no timeout, no error")
cairn.setup({ timeout = 10000 })

-- A failing plan still shows its output, and notifies once.
T.respond("sync --plan", "partial\n", 1, "tmux not running")
vim.cmd("wincmd p")
cairn.plan()
T.wait(function()
  return #T.notes == 1
end, "failure notified")
T.eq({ "partial", "tmux not running" }, scratch("cairn://plan/api"), "failed plan output")
T.eq(vim.log.levels.ERROR, T.notes[1].level, "error level")
