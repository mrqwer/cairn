local cairn = require("cairn")
cairn.setup()

-- projects: pick one, :tcd to its root.
local root = T.tmp .. "/src/api"
vim.fn.mkdir(root, "p")
T.respond("project ls", { { id = "api", status = "active", live = "running", windows = 2, root = root } })
T.choose(1)
vim.cmd("Cairn projects")
T.wait(function()
  return vim.fn.getcwd() == root
end, "cwd = project root")
T.eq({ { "project", "ls", "--json" } }, T.calls_of("project", "ls"), "project ls argv")
T.ok(T.shown[1]:find("api", 1, true) and T.shown[1]:find(root, 1, true), "project item shows id and root")

-- tasks: only open/review are offered; a worktree task jumps to its worktree.
local wt = T.tmp .. "/wt/fix-login"
vim.fn.mkdir(wt, "p")
T.respond("task ls", {
  { id = "T1", slug = "old", title = "Old", project = "api", status = "done", repo = root, branch = "task/old", worktree = "" },
  { id = "T2", slug = "fix-login", title = "Fix login", project = "api", status = "open", repo = root, branch = "task/fix-login", worktree = wt },
})
cairn.tasks()
T.wait(function()
  return vim.fn.getcwd() == wt
end, "cwd = task worktree")
T.eq(1, #T.shown, "done tasks are not offered")
T.ok(T.shown[1]:find("fix-login", 1, true), "task item shows slug")

-- agents: resume through the CLI, in a terminal buffer without a timeout
-- (the tool may start there and run for long).
cairn.setup({ timeout = 100 })
T.respond("agents ls", { { id = "01JW00000000000000000000W1", name = "fix login", tool = "claude", project = "api", state = "waiting" } })
T.respond("agents resume", "switched to api\n", nil, nil, 0.5)
cairn.agents()
local resume = { "agents", "resume", "--", "01JW00000000000000000000W1" }
T.wait(function()
  local text = T.term_text(resume)
  return text and text:find("switched to api", 1, true)
end, "resume output in a terminal buffer")
T.eq({ resume }, T.calls_of("agents", "resume"), "resume argv")
T.eq(0, #T.notes, "no timeout, no error")
cairn.setup({ timeout = 10000 })

-- cancelling a picker does nothing.
T.choose(nil)
cairn.agents()
vim.wait(200)
T.eq(1, #T.calls_of("agents", "resume"), "cancel runs nothing")
