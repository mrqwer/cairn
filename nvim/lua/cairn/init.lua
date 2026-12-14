-- cairn for Neovim: pick projects, tasks and agent conversations, show the
-- task and branch in the statusline, open notes anchored to code, run
-- plan/apply. Everything goes through the cairn CLI (see cairn.cli).
-- Guide: docs/guide/nvim.md. Needs Neovim 0.10+.
local cli = require("cairn.cli")

local M = {}

local INFO, WARN = vim.log.levels.INFO, vim.log.levels.WARN

local function notify(msg, level)
  cli.notify(msg, level or INFO)
end

-- The runtime directory this file was loaded from (.../lua/cairn/init.lua).
local plugin_dir = vim.fn.fnamemodify(debug.getinfo(1, "S").source:sub(2), ":p:h:h:h")

--- The absolute file of buf, or nil for a non-file buffer.
local function buf_file(buf)
  buf = buf or 0
  local name = vim.api.nvim_buf_get_name(buf)
  if name == "" or vim.bo[buf].buftype ~= "" or name:match("^%a[%w+.-]*://") then
    return nil
  end
  return vim.fn.fnamemodify(name, ":p")
end

local function jump(dir)
  vim.cmd.tcd(vim.fn.fnameescape(dir))
  vim.cmd.edit(vim.fn.fnameescape(dir))
end

--- Where path sits: cairn project which --json.
local function which(path, opts, cb)
  cli.json({ "project", "which", "--json", "--", path }, opts, cb)
end

--- The project of the current buffer (or directory); cb(id) only when found.
local function current_project(cb)
  local p = buf_file(0) or vim.fn.getcwd()
  which(p, {}, function(w)
    if not w then
      return
    end
    if (w.project or "") == "" then
      return notify("cairn: no project contains " .. p, WARN)
    end
    cb(w.project, w)
  end)
end

-- Pickers ------------------------------------------------------------------

function M.projects()
  cli.json({ "project", "ls", "--json" }, {}, function(rows)
    if not rows then
      return
    end
    if #rows == 0 then
      return notify("cairn: no projects; add one with: cairn project add <id> --root <dir>")
    end
    vim.ui.select(rows, {
      prompt = "cairn project",
      format_item = function(p)
        return string.format("%-16s %-8s %s", p.id, p.live or "", p.root or "")
      end,
    }, function(p)
      if p then
        jump(p.root)
      end
    end)
  end)
end

function M.tasks()
  cli.json({ "task", "ls", "--json" }, {}, function(rows)
    if not rows then
      return
    end
    local open = vim.tbl_filter(function(t)
      return t.status == "open" or t.status == "review"
    end, rows)
    if #open == 0 then
      return notify('cairn: no open tasks; start one with: cairn task new "<title>"')
    end
    vim.ui.select(open, {
      prompt = "cairn task",
      format_item = function(t)
        return string.format("%-24s %-7s %-12s %s", t.slug, t.status, t.project, t.title)
      end,
    }, function(t)
      if t then
        jump((t.worktree or "") ~= "" and t.worktree or t.repo)
      end
    end)
  end)
end

function M.agents()
  cli.json({ "agents", "ls", "--json" }, {}, function(rows)
    if not rows then
      return
    end
    if #rows == 0 then
      return notify("cairn: no conversations; start one with: cairn agents new <tool>")
    end
    vim.ui.select(rows, {
      prompt = "cairn conversation",
      format_item = function(c)
        local name = (c.name or "") ~= "" and c.name or c.id
        return string.format("%-28s %-7s %-12s %s", name, c.tool or "", c.project or "", c.state or "")
      end,
    }, function(c)
      if not c then
        return
      end
      -- In a terminal, without a timeout: resume may start the tool here.
      cli.term({ "agents", "resume", "--", c.id })
    end)
  end)
end

-- Statusline ---------------------------------------------------------------

local cache = {} -- dir -> { text, at, stale, busy }
local MAX_AGE = 5000
local MAX_DIRS = 64

local function refresh(dir, e)
  -- Clear the mark when the refresh starts: a mark set while it runs
  -- queues another one when it ends.
  e.busy, e.stale = true, false
  vim.schedule(function()
    which(dir, { quiet = true }, function(w)
      e.busy, e.at = false, vim.uv.now()
      local text = ""
      if w and (w.project or "") ~= "" then
        local parts = {}
        if w.task then
          parts[#parts + 1] = w.task.slug
        end
        if (w.branch or "") ~= "" then
          parts[#parts + 1] = w.branch
        end
        text = table.concat(parts, " · ")
      end
      if text ~= e.text then
        e.text = text
        pcall(vim.cmd.redrawstatus)
      end
      if e.stale then
        refresh(dir, e)
      end
    end)
  end)
end

--- "<task> · <branch>" for the current buffer, "<branch>", or "". Cached;
--- refreshed in the background, never blocks a redraw.
function M.statusline()
  local win = vim.g.statusline_winid
  local buf = (win and vim.api.nvim_win_is_valid(win)) and vim.api.nvim_win_get_buf(win) or 0
  local file = buf_file(buf)
  local dir = file and vim.fs.dirname(file) or vim.fn.getcwd()
  local e = cache[dir]
  if not e then
    if vim.tbl_count(cache) >= MAX_DIRS then
      cache = {} -- bounded: start over rather than grow
    end
    e = { text = "", at = 0 }
    cache[dir] = e
  end
  if not e.busy and (e.stale or e.at == 0 or vim.uv.now() - e.at > MAX_AGE) then
    refresh(dir, e)
  end
  return e.text
end

-- Notes --------------------------------------------------------------------

local function open_note(ref)
  cli.run({ "knowledge", "show", "--path", "--", ref }, {}, function(ok, out)
    if ok and vim.trim(out) ~= "" then
      vim.cmd.edit(vim.fn.fnameescape(vim.trim(out)))
    end
  end)
end

local function new_note(w, range, sym)
  vim.ui.input({ prompt = "Note title: " }, function(title)
    if not title or vim.trim(title) == "" then
      return
    end
    vim.ui.input({ prompt = "First line: " }, function(line)
      if not line or vim.trim(line) == "" then
        return notify("cairn: empty note, nothing saved", WARN)
      end
      local anchor = w.project .. ":" .. w.rel
      if range then
        anchor = anchor .. "#L" .. range[1] .. (range[2] ~= range[1] and ("-" .. range[2]) or "")
      end
      if sym and sym ~= "" then
        anchor = anchor .. " sym=" .. sym
      end
      local args = { "knowledge", "add", "--project", w.project, "--anchor", anchor, "--text-file", "-", "--json", "--", title }
      cli.json(args, { stdin = "# " .. title .. "\n\n" .. line .. "\n" }, function(res)
        if res and res.ref then
          open_note(res.ref)
        end
      end)
    end)
  end)
end

--- Open the note anchored to the current file, or create one anchored to
--- the file, the lines o.range = {first, last}, and the word under the
--- cursor when o.sym.
---@param o? {range?: integer[], sym?: boolean}
function M.note(o)
  o = o or {}
  local file = buf_file(0)
  if not file then
    return notify("cairn: the buffer is not a file", WARN)
  end
  local sym = o.sym and vim.fn.expand("<cword>") or nil
  which(file, {}, function(w)
    if not w then
      return
    end
    if (w.project or "") == "" then
      return notify("cairn: no project contains " .. file, WARN)
    end
    cli.json({ "knowledge", "ls", "--anchor", w.path, "--json", "--limit", "200" }, {}, function(res)
      if not res then
        return
      end
      local hits = res.hits or {}
      if #hits == 0 then
        return new_note(w, o.range, sym)
      end
      local items = vim.list_extend({}, hits)
      items[#items + 1] = { new = true }
      vim.ui.select(items, {
        prompt = "cairn note",
        format_item = function(h)
          if h.new then
            return "New note…"
          end
          return h.title .. "  (" .. h.ref .. (h.stale and ", stale" or "") .. ")"
        end,
      }, function(h)
        if not h then
          return
        end
        if h.new then
          return new_note(w, o.range, sym)
        end
        open_note(h.ref)
      end)
    end)
  end)
end

-- plan / apply -------------------------------------------------------------

local function scratch(name, text)
  local old = vim.fn.bufnr(name)
  if old > 0 then
    vim.api.nvim_buf_delete(old, { force = true })
  end
  vim.cmd("botright new")
  local buf = vim.api.nvim_get_current_buf()
  vim.bo[buf].buftype = "nofile"
  vim.bo[buf].bufhidden = "wipe"
  vim.bo[buf].swapfile = false
  vim.api.nvim_buf_set_name(buf, name)
  vim.api.nvim_buf_set_lines(buf, 0, -1, false, vim.split(vim.trim(text), "\n", { plain = true }))
  vim.bo[buf].modifiable = false
  vim.keymap.set("n", "q", "<cmd>close<cr>", { buffer = buf, nowait = true })
end

--- cairn plan <project of the current buffer>, shown in a scratch buffer.
function M.plan()
  current_project(function(p)
    local args = { "plan", "--", p }
    cli.run(args, { quiet = true }, function(ok, out, err)
      local text = ok and out or vim.trim(vim.trim(out) .. "\n" .. err)
      if vim.trim(text) == "" then
        text = "(no output)"
      end
      scratch("cairn://plan/" .. p, text)
      if not ok then
        notify("cairn " .. table.concat(args, " ") .. ": " .. err, vim.log.levels.ERROR)
      end
    end)
  end)
end

--- cairn apply <project of the current buffer> (never --prune), in a
--- terminal buffer without a timeout.
function M.apply()
  current_project(function(p)
    cli.term({ "apply", "--", p })
  end)
end

--- cairn agents new <tool> in Neovim's current directory: inside tmux the
--- tool starts at once in a new window of the project and the client
--- switches to it. Map <leader>tu to :Cairn agent claude and so on. No
--- timeout: a first new may open the whole session. No terminal either: it
--- needs no input, and the client moves to the new window anyway.
---@param tool string
function M.agent(tool)
  cli.run({ "agents", "new", "--", tool }, { timeout = false }, function(ok, out)
    if ok then
      notify(vim.trim(out))
    end
  end)
end

-- Setup --------------------------------------------------------------------

local function state_home()
  local s = vim.env.XDG_STATE_HOME
  if s == nil or s == "" or s:sub(1, 1) ~= "/" then
    s = vim.fs.joinpath(vim.env.HOME or "", ".local", "state")
  end
  return s
end

--- Record for cairn doctor that the plugin is loaded: the content is written
--- only when it changed, otherwise only the file time moves.
local function write_marker()
  local v = vim.version()
  local want = {
    nvim = string.format("%d.%d.%d", v.major, v.minor, v.patch),
    plugin = plugin_dir,
    cairn = vim.fn.exepath(cli.config.cmd),
  }
  local dir = vim.fs.joinpath(state_home(), "cairn", "nvim")
  local path = vim.fs.joinpath(dir, "loaded.json")
  local f = io.open(path, "r")
  if f then
    local ok, have = pcall(vim.json.decode, f:read("*a") or "")
    f:close()
    if ok and type(have) == "table" and have.nvim == want.nvim and have.plugin == want.plugin and have.cairn == want.cairn then
      -- Same content: only move its time, so doctor's "loaded N ago" is true.
      local now = os.time()
      vim.uv.fs_utime(path, now, now)
      return
    end
  end
  vim.fn.mkdir(dir, "p")
  local tmp = path .. ".tmp" .. vim.fn.getpid()
  local out = assert(io.open(tmp, "w"))
  out:write(vim.json.encode(want))
  out:close()
  assert(vim.uv.fs_rename(tmp, path))
end

local verbs = { "projects", "tasks", "agents", "note", "plan", "apply" }

--- Configure and register :Cairn. opts.cmd: the cairn binary (default "cairn").
---@param opts? {cmd?: string, timeout?: integer}
function M.setup(opts)
  cli.config = vim.tbl_extend("force", cli.config, opts or {})
  vim.api.nvim_create_user_command("Cairn", function(a)
    local sub = a.fargs[1]
    if sub == "note" then
      M.note({ range = a.range > 0 and { a.line1, a.line2 } or nil, sym = a.fargs[2] == "sym" })
    elseif sub == "agent" then
      if a.fargs[2] == nil then
        return notify("usage: :Cairn agent claude|codex|agy (or another tool)", WARN)
      end
      M.agent(a.fargs[2])
    elseif vim.tbl_contains(verbs, sub) then
      M[sub]()
    else
      notify("usage: :Cairn " .. table.concat(verbs, "|") .. "|agent <tool>", WARN)
    end
  end, {
    nargs = "+",
    range = true,
    desc = "cairn: projects, tasks, agents, agent <tool>, note [sym], plan, apply",
    complete = function(_, line)
      if line:match("Cairn%s+note%s+") then
        return { "sym" }
      end
      if line:match("Cairn%s+agent%s+") then
        return { "claude", "codex", "agy" }
      end
      return vim.list_extend(vim.deepcopy(verbs), { "agent" })
    end,
  })
  local group = vim.api.nvim_create_augroup("cairn", { clear = true })
  vim.api.nvim_create_autocmd({ "BufEnter", "FocusGained", "DirChanged", "BufWritePost" }, {
    group = group,
    callback = function()
      for _, e in pairs(cache) do
        e.stale = true
      end
    end,
  })
  local ok, err = pcall(write_marker)
  if not ok then
    notify("cairn: cannot record the plugin for cairn doctor: " .. tostring(err), WARN)
  end
end

return M
