local path = vim.env.XDG_STATE_HOME .. "/cairn/nvim/loaded.json"
T.eq(nil, T.read(path), "no marker before setup")
require("cairn").setup()
local m = vim.json.decode((assert(T.read(path), "marker written")))
local v = vim.version()
T.eq(string.format("%d.%d.%d", v.major, v.minor, v.patch), m.nvim, "nvim version")
T.eq(T.rtp, m.plugin, "plugin dir")
T.eq(T.tmp .. "/bin/cairn", m.cairn, "cairn as Neovim finds it")
local ino = vim.uv.fs_stat(path).ino
require("cairn").setup()
T.eq(ino, vim.uv.fs_stat(path).ino, "unchanged marker is not rewritten")
require("cairn").setup({ cmd = "no-such-cairn" })
T.eq("", vim.json.decode(T.read(path)).cairn, "cairn not found is recorded")

-- Every setup() is a load: an unchanged marker only gets its time moved
-- (cairn doctor shows "loaded N ago" from it), it is not rewritten.
require("cairn").setup()
local old = 946684800 -- 2000-01-01
assert(vim.uv.fs_utime(path, old, old))
ino = vim.uv.fs_stat(path).ino
require("cairn").setup()
local st = vim.uv.fs_stat(path)
T.eq(ino, st.ino, "not rewritten")
T.ok(st.mtime.sec > os.time() - 60, "mtime moved to now: " .. st.mtime.sec)
