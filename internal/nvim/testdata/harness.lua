-- Test harness: nvim --headless --clean -u NONE -l harness.lua <spec>.
-- Gives the spec a global T with helpers, runs it, prints SPEC OK.
local spec = assert(_G.arg[1], "usage: harness.lua <spec>")

T = {}
T.tmp = assert(vim.env.TEST_TMP)
T.rtp = assert(vim.env.TEST_RTP)
T.fake = assert(vim.env.FAKE_DIR)
T.log = assert(vim.env.FAKE_LOG)

local function write(path, data)
  vim.fn.mkdir(vim.fs.dirname(path), "p")
  local f = assert(io.open(path, "w"))
  f:write(data)
  f:close()
end
T.write = write

function T.read(path)
  local f = io.open(path, "r")
  if not f then
    return nil
  end
  local s = f:read("*a")
  f:close()
  return s
end

--- Canned answer of the fake cairn for "<arg1> <arg2>": out is a string or
--- a table (encoded as JSON); exit and err optional.
function T.respond(key, out, exit, err)
  key = key:gsub(" ", "_")
  if type(out) == "table" then
    out = vim.json.encode(out)
  end
  if out then
    write(T.fake .. "/" .. key .. ".out", out)
  end
  if exit then
    write(T.fake .. "/" .. key .. ".exit", tostring(exit))
  end
  if err then
    write(T.fake .. "/" .. key .. ".err", err)
  end
end

--- Every call of the fake cairn so far, each an argv list.
function T.calls()
  local s = T.read(T.log) or ""
  local out = {}
  for line in s:gmatch("([^\n]*)\n") do
    local argv = {}
    for a in line:gmatch("([^\31]*)\31") do
      argv[#argv + 1] = a
    end
    out[#out + 1] = argv
  end
  return out
end

--- Calls whose first two arguments are a and b.
function T.calls_of(a, b)
  return vim.tbl_filter(function(c)
    return c[1] == a and (b == nil or c[2] == b)
  end, T.calls())
end

function T.wait(cond, what)
  if not vim.wait(5000, cond, 10) then
    error("timed out waiting for " .. (what or "condition"), 2)
  end
end

function T.eq(want, got, what)
  if not vim.deep_equal(want, got) then
    error((what or "value") .. ": want " .. vim.inspect(want) .. ", got " .. vim.inspect(got), 2)
  end
end

function T.ok(v, what)
  if not v then
    error((what or "assertion") .. " failed", 2)
  end
end

-- vim.ui stubs: T.choose(i) picks the i-th item (nil cancels); the shown
-- items are kept in T.shown. T.inputs is a queue of answers.
T.shown, T.inputs, T.prompts = nil, {}, {}
local choice = 1
function T.choose(i)
  choice = i
end
vim.ui.select = function(items, opts, on_choice)
  T.shown = {}
  for _, it in ipairs(items) do
    T.shown[#T.shown + 1] = opts.format_item and opts.format_item(it) or tostring(it)
  end
  on_choice(choice and items[choice] or nil, choice)
end
vim.ui.input = function(opts, on_confirm)
  T.prompts[#T.prompts + 1] = opts.prompt
  on_confirm(table.remove(T.inputs, 1))
end

-- Notifications are recorded, not shown.
T.notes = {}
vim.notify = function(msg, level)
  T.notes[#T.notes + 1] = { msg = msg, level = level }
end

dofile(spec)
io.stdout:write("SPEC OK\n")
