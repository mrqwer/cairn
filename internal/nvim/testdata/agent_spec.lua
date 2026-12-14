local cairn = require("cairn")
cairn.setup()

-- :Cairn agent <tool> runs cairn agents new <tool> in Neovim's directory.
local dir = T.tmp .. "/src/api"
vim.fn.mkdir(dir, "p")
vim.cmd.cd(dir)
T.respond("agents new", "created agent claude-abc123 (01J, claude) in api, pane api/agent-01j/1\n")
vim.cmd("Cairn agent claude")
T.wait(function()
  return #T.calls_of("agents", "new") == 1
end, "agents new")
T.eq({ "agents", "new", "--", "claude" }, T.calls_of("agents", "new")[1], "argv")
T.wait(function()
  return #T.notes == 1
end, "notified")
T.ok(T.notes[1].msg:find("created agent claude-abc123", 1, true), "output shown")
T.eq(vim.log.levels.INFO, T.notes[1].level, "info level")
T.eq(dir, vim.fn.resolve(T.read(T.fake .. "/cwd") and vim.trim(T.read(T.fake .. "/cwd")) or ""), "run in the cwd")

-- A slow new (it may open the whole session) is not killed by the query
-- timeout.
T.notes = {}
cairn.setup({ timeout = 100 })
T.respond("agents new", "created agent codex-def456\n", nil, nil, 0.4)
vim.cmd("Cairn agent codex")
T.wait(function()
  return #T.notes == 1
end, "slow new notified")
T.ok(T.notes[1].msg:find("created agent codex-def456", 1, true), "slow new finished: " .. T.notes[1].msg)
cairn.setup({ timeout = 10000 })

-- Without a tool: usage; an unknown tool is passed on (adapters are data).
T.notes = {}
vim.cmd("Cairn agent")
T.eq(1, #T.notes, "usage")
T.ok(T.notes[1].msg:find("Cairn agent claude|codex|agy", 1, true), "usage text")
T.eq({ "claude", "codex", "agy" }, vim.fn.getcompletion("Cairn agent ", "cmdline"), "completion")
