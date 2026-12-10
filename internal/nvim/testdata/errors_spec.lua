local cairn = require("cairn")
cairn.setup()

-- A failing command: one ERROR with the command and cairn's stderr.
T.respond("project ls", "", 2, "config broken: projects/api.toml")
cairn.projects()
T.wait(function()
  return #T.notes == 1
end, "notify")
T.eq(vim.log.levels.ERROR, T.notes[1].level, "level")
T.eq("cairn project ls --json: config broken: projects/api.toml", T.notes[1].msg, "message")

-- Output that is not JSON.
T.respond("task ls", "not json")
cairn.tasks()
T.wait(function()
  return #T.notes == 2
end, "notify json")
T.eq("cairn task ls --json: output is not JSON", T.notes[2].msg, "json message")

-- A missing binary.
cairn.setup({ cmd = T.tmp .. "/nowhere/cairn" })
cairn.agents()
T.wait(function()
  return #T.notes == 3
end, "notify missing")
T.ok(T.notes[3].msg:find("cannot run " .. T.tmp .. "/nowhere/cairn", 1, true), "missing binary message: " .. T.notes[3].msg)

-- Unknown verb.
vim.cmd("Cairn nope")
T.ok(T.notes[4].msg:find("usage: :Cairn projects|tasks|agents|note|plan|apply", 1, true), "usage")
