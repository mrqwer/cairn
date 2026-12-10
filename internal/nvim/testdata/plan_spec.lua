local cairn = require("cairn")
cairn.setup()

local dir = T.tmp .. "/src/api"
vim.fn.mkdir(dir, "p")
T.respond("project which", { path = dir .. "/x.go", project = "api", root = dir, rel = "x.go", branch = "main", task = vim.NIL })
T.respond("plan api", "+ session api\n+ window api/main\n")
T.respond("apply api", "created session api\n")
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
T.eq({ "plan", "api" }, T.calls_of("plan")[1], "plan argv")
T.eq("nofile", vim.bo[vim.fn.bufnr("cairn://plan/api")].buftype, "scratch buffer")

vim.cmd("wincmd p")
cairn.apply()
T.wait(function()
  return scratch("cairn://apply/api") ~= nil
end, "apply buffer")
T.eq({ "created session api" }, scratch("cairn://apply/api"), "apply output")
T.eq({ "apply", "api" }, T.calls_of("apply")[1], "apply argv, never --prune")

-- A failing plan still shows its output, and notifies once.
T.respond("plan api", "partial\n", 1, "tmux not running")
vim.cmd("wincmd p")
cairn.plan()
T.wait(function()
  return #T.notes == 1
end, "failure notified")
T.eq({ "partial", "tmux not running" }, scratch("cairn://plan/api"), "failed plan output")
T.eq(vim.log.levels.ERROR, T.notes[1].level, "error level")
