local cairn = require("cairn")
cairn.setup()

local dir = T.tmp .. "/src/api"
local file = dir .. "/main.go"
T.write(file, "package main\n\nfunc main() {\n\tprintln(1)\n}\n")
local note = T.tmp .. "/kb/api/pool.md"
T.write(note, "# Pool\n")
T.respond("project which", { path = file, project = "api", root = dir, rel = "main.go", branch = "main", task = vim.NIL })

-- An existing note: listed, picked, opened by its path.
T.respond("knowledge ls", { hits = { { ref = "api/pool.md", title = "Pool", stale = true } }, skipped = {} })
T.respond("knowledge show", note .. "\n")
vim.cmd.edit(file)
T.choose(1)
vim.cmd("Cairn note")
T.wait(function()
  return vim.api.nvim_buf_get_name(0) == note
end, "note opened")
T.eq({ "knowledge", "ls", "--anchor", file, "--json", "--limit", "200" }, T.calls_of("knowledge", "ls")[1], "ls argv")
T.eq({ "knowledge", "show", "--path", "--", "api/pool.md" }, T.calls_of("knowledge", "show")[1], "show argv")
T.eq({ "Pool  (api/pool.md, stale)", "New note…" }, T.shown, "note items")

-- A new note on lines 3-5 and the symbol under the cursor; the title has
-- quotes, a semicolon and spaces, and starts with a dash.
vim.cmd.edit(file)
vim.api.nvim_win_set_cursor(0, { 3, 6 }) -- on "main"
T.choose(2)
local title = [[-it's "a"; test $(x)]]
T.inputs = { title, "first line" }
T.respond("knowledge add", { ref = "api/new.md" })
cairn.note({ range = { 3, 5 }, sym = true })
T.wait(function()
  return #T.calls_of("knowledge", "add") == 1
end, "knowledge add")
T.eq({ "knowledge", "add", "--project", "api", "--anchor", "api:main.go#L3-5 sym=main", "--text-file", "-", "--json", "--", title },
  T.calls_of("knowledge", "add")[1], "add argv")
T.eq("# " .. title .. "\n\nfirst line\n", T.read(T.fake .. "/stdin"), "add stdin")
T.wait(function()
  return #T.calls_of("knowledge", "show") == 2
end, "the new note opened")
T.eq(0, #T.notes, "no notification on success")

-- The command form with a one-line range; no notes yet, so no picker.
T.respond("knowledge ls", { hits = {}, skipped = {} })
T.inputs = { "One line", "body" }
vim.cmd.edit(file)
T.shown = nil
vim.cmd("2Cairn note")
T.wait(function()
  return #T.calls_of("knowledge", "add") == 2 and #T.calls_of("knowledge", "show") == 3
end, "second add and open")
T.eq(nil, T.shown, "no picker without notes")
T.eq("api:main.go#L2", T.calls_of("knowledge", "add")[2][6], "single-line anchor")
T.eq({ "knowledge", "show", "--path", "--", "api/new.md" }, T.calls_of("knowledge", "show")[3], "opens the new note")

-- An empty first line saves nothing.
T.inputs = { "Title", "" }
vim.cmd.edit(file)
local seen = #T.notes
cairn.note()
T.wait(function()
  return #T.notes > seen
end, "empty note notice")
T.ok(T.notes[#T.notes].msg:find("nothing saved", 1, true), "empty note refused")
T.eq(2, #T.calls_of("knowledge", "add"), "nothing added")

-- A non-file buffer is refused without calling cairn.
local before = #T.calls()
vim.cmd("enew")
vim.bo.buftype = "nofile"
cairn.note()
T.eq(before, #T.calls(), "no call for a non-file buffer")
