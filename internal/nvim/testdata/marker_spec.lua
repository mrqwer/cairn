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
