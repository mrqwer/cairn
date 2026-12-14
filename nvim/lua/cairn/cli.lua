-- Calls to the cairn binary: always an argv list (vim.system, or a terminal
-- job), never a shell string. Callbacks run on the main loop. Read-only
-- queries have a timeout; commands that change things have none: run in a
-- terminal (M.term), or with M.run and opts.timeout = false.
local M = {}

M.config = { cmd = "cairn", timeout = 10000 }

local function notify(msg, level)
  vim.notify(msg, level or vim.log.levels.ERROR, { title = "cairn" })
end
M.notify = notify

local function label(args)
  return "cairn " .. table.concat(args, " ")
end

--- Run cairn with args. cb(ok, stdout, err) on the main loop; a failure
--- (non-zero exit, missing binary) is notified unless opts.quiet.
---@param args string[]
---@param opts? {stdin?: string, quiet?: boolean, timeout?: false}
---@param cb fun(ok: boolean, out: string, err: string) out is stdout even on failure
function M.run(args, opts, cb)
  opts = opts or {}
  local argv = { M.config.cmd }
  vim.list_extend(argv, args)
  local function fail(msg, out)
    if not opts.quiet then
      notify(label(args) .. ": " .. msg)
    end
    cb(false, out or "", msg)
  end
  local timeout = M.config.timeout
  if opts.timeout == false then
    timeout = nil -- a command that changes things: never killed midway
  end
  local ok, err = pcall(vim.system, argv, { text = true, stdin = opts.stdin, timeout = timeout }, function(r)
    vim.schedule(function()
      if r.code ~= 0 then
        local msg = vim.trim(r.stderr or "")
        if msg == "" then
          msg = vim.trim(r.stdout or "")
        end
        if msg == "" then
          msg = "exit " .. r.code
        end
        fail(msg, r.stdout)
      else
        cb(true, r.stdout or "", r.stderr or "")
      end
    end)
  end)
  if not ok then
    vim.schedule(function()
      fail("cannot run " .. M.config.cmd .. ": " .. tostring(err))
    end)
  end
end

--- Run cairn with args in a terminal buffer in a new window, with no
--- timeout: for commands that change things or start a tool (apply,
--- agents resume), which may run long or need a terminal. q closes it.
---@param args string[]
function M.term(args)
  local argv = { M.config.cmd }
  vim.list_extend(argv, args)
  vim.cmd("botright new")
  local buf = vim.api.nvim_get_current_buf()
  local ok, job
  if vim.fn.has("nvim-0.11") == 1 then
    ok, job = pcall(vim.fn.jobstart, argv, { term = true })
  else
    ok, job = pcall(vim.fn.termopen, argv)
  end
  if not ok or job <= 0 then
    vim.cmd("close")
    return notify(label(args) .. ": cannot run " .. M.config.cmd .. (ok and "" or (": " .. tostring(job))))
  end
  vim.b[buf].cairn_args = args
  vim.keymap.set("n", "q", "<cmd>close<cr>", { buffer = buf, nowait = true })
end

--- Run cairn with args and decode its JSON stdout. cb(value) or cb(nil, err).
---@param args string[]
---@param opts? {stdin?: string, quiet?: boolean}
---@param cb fun(v: any, err?: string)
function M.json(args, opts, cb)
  opts = opts or {}
  M.run(args, opts, function(ok, out, err)
    if not ok then
      return cb(nil, err)
    end
    local dok, v = pcall(vim.json.decode, out, { luanil = { object = true, array = true } })
    if not dok then
      if not opts.quiet then
        notify(label(args) .. ": output is not JSON")
      end
      return cb(nil, "output is not JSON")
    end
    cb(v)
  end)
end

return M
