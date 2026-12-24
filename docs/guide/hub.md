# The team hub

A small server you run yourself, so that teammates can hand work to each other: a spec, a bug report
or "please check this". Each handoff has a spec, an optional contract, a list of open points and a
state. Your agent prepares and reviews it against your code; people decide.

- [What it is and is not](#what-it-is-and-is-not)
- [Run a hub](#run-a-hub)
- [Members](#members)
- [A day with the hub](#a-day-with-the-hub)
- [Discussion rules](#discussion-rules)
- [Notifications](#notifications)
- [Spec template](#spec-template)
- [Agents](#agents)
- [Security](#security)

## What it is and is not

It **is** a store for text and states: specs, contracts, points, messages, and who is waiting on whom.
It is one process on files, with no database.

It is **not**:

- a way to reach someone else's machine. The hub cannot start, stop, prompt or approve anything on a
  member's computer. Each person controls only their own agents.
- a place for code. Send spec text and contracts. Evidence is a reference such as `api/cart.go:88`,
  never file content.
- a chat for agents. Discussion is a list of points, and it stops when it stops making progress.
- a tracker. `--ref SHOP-42` stores a link; cairn does not talk to Jira.

Every member can read every handoff on the hub (`cairn handoff ls --all`).

## Run a hub

Install cairn on a server the whole team can reach (see [install.md](install.md)). The hub needs no
tmux. On Windows, `cairn-desk hub serve` does the same <!-- verify -->.

Pick one of four ways. Tailscale is not required. The default port is 8740. `--data` is the directory
where the hub keeps everything; run one hub per directory.

### TLS with your own certificate

```
cairn hub serve --data /srv/cairn-hub --listen :8740 --cert hub.crt --key hub.key
```

Members join `https://hub.work.example:8740`. Their machines must trust the certificate: one from your
company CA or a public CA works when the machines already trust that CA. Otherwise each member passes
the CA file to `hub join --ca` (below).

**Self-signed, on a LAN without a CA.** Make a certificate whose names include every name and address
members use to reach the hub (OpenSSL 1.1.1 or newer):

```
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 825 \
  -keyout hub.key -out hub.crt -subj "/CN=cairn hub" \
  -addext "subjectAltName=DNS:hub.work.lan,DNS:localhost,IP:10.0.0.5"
cairn hub serve --data /srv/cairn-hub --listen :8740 --cert hub.crt --key hub.key
```

Send `hub.crt` (never `hub.key`) to each member with their join code. They join with it:

```
cairn hub join https://10.0.0.5:8740 ABCDE-FGHIJ --ca hub.crt
```

cairn keeps the path of that file with the tokens and trusts it for every later hub call (command
line, cairn web, the agent tools), on top of the system's CAs. Keep the file where it is. A company CA
works the same way: `--ca company-root.pem`. Without `--ca`, joining an untrusted hub fails with
"the hub's certificate is not trusted here … join with it: hub join URL CODE --ca ca.pem".

### Behind nginx or a corporate proxy

The proxy does TLS. The hub serves plain HTTP on loopback only, on the same machine.

```
cairn hub serve --data /srv/cairn-hub --behind-proxy      # listens on 127.0.0.1:8740
```

```nginx
server {
    listen 443 ssl;
    server_name hub.work.example;
    ssl_certificate     /etc/ssl/hub.crt;
    ssl_certificate_key /etc/ssl/hub.key;

    location / {
        proxy_pass http://127.0.0.1:8740;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;   # join rate limit per member
        proxy_buffering off;          # events are a live stream (SSE)
        proxy_read_timeout 1h;
        client_max_body_size 1m;
    }
}
```

The proxy must pass the `Authorization` header through unchanged. The hub sends a heartbeat every 25
seconds, so an idle stream stays open.

### Tailscale serve

```
cairn hub serve --data /srv/cairn-hub --behind-proxy
tailscale serve --bg 8740            # https://<machine>.<tailnet>.ts.net
```

If `cairn web phone` already uses port 443 on that machine, choose another:
`tailscale serve --bg --https=8443 8740`.

### Plain HTTP (trusted LAN or tests only)

```
cairn hub serve --data ./hub --listen :8740 --insecure-http
```

> **Warning.** Tokens and specs travel in clear text. Anyone on the network path can read them and act
> as you. Use this only to try the hub or on a network you fully trust.

Without one of `--cert/--key`, `--behind-proxy` or `--insecure-http` the hub refuses to start.

### Keep it running

`hub serve` runs in the foreground. Use your usual service manager, for example a systemd unit:

```ini
[Service]
User=cairnhub
ExecStart=/usr/local/bin/cairn hub serve --data /srv/cairn-hub --behind-proxy
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

**Backup** is a copy of the `--data` directory. Restore it and start the hub again: members, tokens,
handoffs and event ids survive.

## Members

Invite and remove on the hub machine, against the same `--data` directory, as the user that runs the
hub. The hub does not have to be restarted.

```
cairn hub invite bek  --role backend  --data /srv/cairn-hub
cairn hub invite fay  --role frontend --data /srv/cairn-hub
cairn hub invite kim  --role qa       --data /srv/cairn-hub
```

Each prints a join code: one use, valid for 24 hours. Send it to the person. On their machine:

```
cairn hub join https://hub.work.example:8740 ABCDE-FGHIJ
cairn hub status                 # who you are, is the hub reachable, what waits for you
cairn hub members
```

With cairn-desk use `cairn-desk hub join …` <!-- verify -->. cairn and cairn-desk join separately.

To remove a member (their tokens stop working at once; their handoffs stay):

```
cairn hub remove fay --data /srv/cairn-hub
```

There is no token rotation command. If a token may have leaked, `remove` the member and `invite` again.

**Names and roles.** A name is lower-case letters, digits, `.`, `_` or `-`, up to 32 characters. The
built-in roles are `backend`, `frontend`, `qa` and `other`; you can use your own. A handoff goes to a
member (`--to fay`) or to a role (`--to backend`). The first member of the role who replies takes it.

## A day with the hub

Team: **kim** (QA), **bek** (backend), **fay** (frontend). The Jira task is `SHOP-42`, "cart total is
off by one cent".

You can do each step on the command line, as below. An agent can draft and review for you
(see [Agents](#agents)); accepting, deciding and closing are always a person's action.

### 1. QA reports the bug

kim's agent drafts `bug.md` (see the [template](#spec-template)) from what it found. kim reads it and
sends it:

```
cairn handoff send --to backend --kind bug --ref SHOP-42 \
  --title "Cart total off by one cent" --spec bug.md          # sent #1
```

### 2. Backend's agent takes a first pass

bek is notified. `#1` went to the role `backend`, so first a person of that role takes it: the
inbox's **Take it** button, cairn-desk's **Start review** (it takes the handoff, then opens a session
with a first-pass prompt), or:

```
cairn handoff take 1
```

Until a person takes a role handoff, agents cannot post on it. Then bek opens a session and says:
*"review handoff #1"*. The agent reads it, checks the code and opens a `fact` point with evidence. By
hand, the same step is:

```
cairn handoff reply 1 --op open --point-kind question --class fact \
  --text "Is the expected total rounded per line or once at the end?" \
  --evidence api/cart/total.go:41
```

kim (or kim's agent) answers with evidence:

```
cairn handoff reply 1 --op answer --point 1 --text "Once, at the end." \
  --evidence docs/pricing.md=rounding
```

The one who raised a point resolves it. An agent may do this for a `fact` point, with evidence:

```
cairn handoff reply 1 --op resolve --point 1 --text "Round once, at the end." \
  --evidence api/cart/total.go:41
```

### 3. Final call

No points are open, so the hub posts the final call to both people. Both read the spec and accept it:

```
cairn handoff show 1        # prints "spec (revision 1 of 1 …)"
cairn handoff accept 1      # bek: "accepted revision 1"
cairn handoff accept 1      # kim
```

An accept names the revision it accepts: the inbox sends the one on screen; `accept --rev N` the one
you read; plain `accept` the current one (and prints it). If the spec changed after the revision you
read, the hub refuses with "spec changed, re-read": read it again, then accept. A decision is pinned
the same way: `decide` sends the revision on screen (the CLI: the current one).

`#1` is completed: both sides agree on what the bug is. The fix itself is tracked in Jira as usual.

A handoff with nothing to ask reaches the final call when the receiver accepts it right away
(`cairn handoff accept ID`), or when the sender sends it with `--direct`. A note does not.

### 4. Backend hands a spec to frontend

The fix adds a field. bek sends it straight to the final call (`--direct`), links it to the bug and
asks QA to verify:

```
cairn handoff send --to fay --ref SHOP-42 --parent 1 \
  --title "Show the total computed by the server" \
  --spec spec.md --contract total.yaml --verify-by qa --direct        # sent #2
```

### 5. Frontend accepts, "yes, if"

fay reads it and accepts with a condition:

```
cairn handoff show 2
cairn handoff accept 2 --if "GET /cart returns total_cents too"
cairn handoff contract 2 --save     # → contracts/2-show-the-total-computed-by-the-server.yaml
```

`--save` writes into the project's `handoff.contract_dir` (default `contracts/`, relative to the
root of the cairn project you are in; `cairn settings handoff.contract_dir api/contracts` changes it),
or into a folder you give: `--save api/`. The extension follows the content (`.yaml`, `.json`,
`.txt`). `cairn handoff contract 2 > FILE` still prints it.

The sender of a `--direct` handoff has already accepted, so `#2` is completed. If fay has a question
instead, she opens a point; the handoff then becomes a normal discussion and both people accept again.

### 6. QA verifies and closes

Because of `--verify-by qa`, the hub creates `#3`, a `verify` handoff from fay to QA. It carries the
contract, the resolved points, the spec and the conditions as checkboxes. kim tests and closes it:

```
cairn handoff ls --inbox
cairn handoff show 3
cairn handoff accept 3          # verified
```

If it fails: `cairn handoff reject 3 --text "Still off by one cent for 3 items"`, then send a new bug
with `--parent 3`.

### Commands

```
cairn handoff ls [--inbox|--all] [--json]
cairn handoff show ID [--json]
cairn handoff send --to MEMBER|ROLE --title T --spec FILE|- [--kind spec|bug|verify] [--contract FILE]
                   [--ref R] [--parent ID] [--verify-by R] [--direct] [--mode M]
                   [--max-agent-turns N] [--due YYYY-MM-DD]
cairn handoff reply ID --op open|answer|resolve|revise|note|decide|reopen|call
cairn handoff take ID                      # take a handoff sent to your role
cairn handoff accept ID [--if TEXT] [--rev N]
cairn handoff decide ID POINT TEXT|OPTION_NUMBER
cairn handoff reject ID [--text WHY]       # the receiver
cairn handoff cancel ID [--text WHY]       # the sender
cairn handoff contract ID [--rev N] [--save [DIR]]
cairn handoff drafts [--json]  |  drafts show ID  |  send-draft ID  |  drop-draft ID
cairn handoff work ID [-p PROJECT] [--tool claude|codex]   # a completed handoff you received, or an open verify one
cairn handoff skill [--install DIR [--force]]
cairn hub token --store file|keychain     # where the person token is kept (see Security)
```

Write `ID` as a plain number: `cairn handoff show 12`. The commands also take `#12`, but a shell
reads an unquoted `#` as the start of a comment, so `show #12` reaches cairn as `show`; quote it
(`'#12'`) if you paste one.

## Discussion rules

**States.** `submitted` → `working` → `final-call` → `completed`. `input-required` means a person has
to act. A handoff can also end as `rejected` (by the receiver) or `canceled` (by the sender).

**Points, not chat.** You raise a point against the current revision of the spec: a `question`,
`objection` or `proposal`. A `note` is free text and does not count as progress.

**Fact or decision.** Every point has a class.

- `fact`: checkable in code (a name, a format, an existing endpoint). An agent may resolve it, with
  evidence, if it raised it.
- `decision`: a product choice, trade-off, scope or breaking change. It goes to a person at once. An
  agent that raises one must give at least two options:

```
cairn handoff reply 4 --op open --point-kind objection --class decision \
  --text "Removing the old field breaks mobile 3.x" \
  --option "keep it for one release" --option "remove it now"
cairn handoff decide 4 1 1        # handoff 4, point 1, option 1
```

**Evidence.** An agent cannot open a point without at least one `--evidence REF[=NOTE]`. A reference
is a path with an optional line, or a URL.

**Spec changes.** `revise` posts a new revision (`--text-file spec-v2.md`, `--contract api.yaml`). The
sender can do it at any time. The receiver can only take up a `proposal` point (`--point N`). Old
revisions are kept.

**Stopping is by progress.** A new point, an answer with evidence, a resolved point or a new revision
is progress. After two agent turns in a row without progress, the agents stop and the handoff waits for
a person. A person's message lets them continue. Separately, each handoff has a budget of 20 agent
turns (`--max-agent-turns`) that does not reset; it only protects your plan limits.

**Modes**, set by the sender with `--mode` (default: the `hub.mode` setting, `facts-auto` unless you
change it):

| Mode | Agents |
|---|---|
| `facts-auto` (default) | exchange and resolve `fact` points; everything else waits for people |
| `review` | write drafts; you send each one |
| `manual` | only draft |

In `review` and `manual` the hub itself refuses agent messages, and an agent's spec revision is always
a draft, in every mode: an agent that calls the hub directly gets the same answer as its tools.

**Final call.** With no open points, the hub asks both people to accept the spec revision, contract
and resolved points. A new objection cancels the final call and reopens the discussion; earlier accepts
are dropped. `--if` adds "yes, if" conditions; they are listed on the handoff and in the verify handoff.

**Needs a call.** Some points are better talked through. Mark one:

```
cairn handoff reply 4 --op call --point 1
```

`cairn handoff show 4` then prints a short **agenda** of those points and their options, ready to paste
into a meeting invite. After the meeting, a person records the result with `decide`.

**What only people can do:** send, take, accept, decide, reject, cancel, reopen and call. The hub
refuses these from an agent. In the inbox, a settled point shows **Reopen** while the handoff is in
the final call or waits for input; a new spec revision is posted from the command line
(`reply --op revise`) or sent from an agent's draft.

## Notifications

The hub emits only four events to the people concerned: a new handoff, a point that needs you, a final
call and a closed handoff.

cairn decides when to show them while `cairn web` (or its service, `cairn web service install`) runs;
cairn-desk does the same <!-- verify -->:

- **At once** only when you are blocking someone: a point needs you, a final call (a `--direct`
  handoff is one from the start), or a new handoff due within a day.
- **Everything else** goes into a digest, by default at 09:00 and 14:00, and into the inbox badge.
- **Quiet hours**, by default 19:00-09:00, hold even the immediate ones until they end.

```
cairn settings hub.digest "09:00,14:00"      # "" = no digest, only the badge
cairn settings hub.quiet "19:00-09:00"       # "" = no quiet hours
```

Notifications take the same path as agent notifications: a desktop notification when
`agents.notify.enabled` is on, a phone push to `notify.url` when it is set ([phone.md](phone.md)), both
within `agents.notify.max_per_minute`. A push names the handoff (id, title), never the spec; tapping it
opens the Hub screen when `ui.web.origin` is set. The badge starts at the handoffs waiting on you when
`cairn web` (or cairn-desk) starts, then counts what arrives. Events that came while it was stopped
show as one "while you were away" notification (outside quiet hours); the last event seen is kept in
`hub/inbox-state.json` under the state directory. The screen says *connected* only while the hub
answered within the last minute; a member removed from the hub sees "removed from hub — join again".
After `hub join` to another hub, the running app follows the new one within half a minute.

In cairn web, the **Hub** screen (rail, `g b`, and the phone's bottom bar) shows the inbox: the list,
each handoff with its points, buttons to accept, decide or reject, a form for a new handoff, and the
drafts your agents left, to send or delete. The rail and the bar show the unread count, and handoffs
waiting on you (a point that needs you, a final call, a handoff to your role nobody took) are also in
**Needs you** on the home page. The
command line always shows the current state: `cairn hub status`,
`cairn handoff ls --inbox`. Every handoff shows who it is waiting on and for how long. The inbox is
sorted by due date, then by waiting time.

## Spec template

`spec` and `bug` handoffs use these markdown sections. A missing section, or a spec over 16 KiB, is a
warning, not a block. The hard limit is 256 KiB for a spec and for a contract.

```markdown
## Context
## What is needed
## Contract (API/fields/errors)
## Acceptance criteria
## Out of scope
```

Keep one change per handoff. QA verifies against the acceptance criteria.

## Agents

After you join a hub, the claude and codex sessions cairn starts get four tools:
`handoff_draft`, `handoff_inbox`, `handoff_show` and `handoff_reply`, served by `cairn mcp`. cairn
passes them to each launch (claude: `--mcp-config` with a file cairn writes under its state directory;
codex: `-c mcp_servers.cairn.…`) and never edits `~/.claude.json` or `~/.codex/config.toml`. A session
already running when you join gets them at its next start. The adapter field `mcp_args` says how
([agents.md](agents.md)). cairn-desk does the same with `cairn-desk mcp`.

The agent uses its own token, so it cannot accept, decide or close. It does not send a new handoff: it
saves a draft, and you send it (or use the Hub screen's Drafts tab):

```
cairn handoff drafts            # what your agents drafted (--json: the full text)
cairn handoff drafts show ID    # every field it will send: to, kind, mode, direct, verify_by, parent,
                                # due, ref, max_agent_turns, spec, contract (or the reply's fields)
cairn handoff send-draft ID     # send it as you, then delete it
cairn handoff drop-draft ID     # delete it unsent
```

The Drafts tab shows the same fields. A draft holds only what an agent may write: a new handoff, or a
reply with `open`, `answer`, `resolve`, `revise` or `note`. Sending checks the file again (a draft
holding `accept`, `decide`, `cancel` or another member's name is refused), and the Drafts tab sends
only the version you saw: a file changed after you opened the tab is refused with "re-read". A second
click on Send, or a send from another window at the same time, gets "already being sent".

A handoff sent to a role needs a person to take it before agents post on it (Take it, Start review or
`handoff take`). An agent's reply on such a handoff in `facts-auto` mode tells it to ask you.

In `facts-auto` mode, replies on `fact` points go out by themselves. The hub never starts an agent: the
receiver starts theirs ("review handoff #12").

### In your agent

Three MCP prompts come with the tools. In Claude Code they are slash commands (arguments in
order, separated by spaces); other clients that support MCP prompts list them too:

```
/mcp__cairn__review-handoff 12          # first pass: facts with path:line, decisions with 2-3 options
/mcp__cairn__draft-spec frontend spec SHOP-42   # this conversation → a handoff draft you send
/mcp__cairn__verify-fix 14              # QA: PASS/FAIL per acceptance criterion and "yes, if"
```

cairn-desk sessions get the same commands from `cairn-desk mcp`. The rules agents follow are also
an Agent Skill, `cairn-handoff`. cairn never installs it by itself:

```
cairn handoff skill                     # print SKILL.md
cairn handoff skill --install .         # .claude/skills/cairn-handoff/SKILL.md and
                                        # .agents/skills/cairn-handoff/SKILL.md in this project
```

A different SKILL.md already there is kept unless you add `--force`.

When a handoff you received is completed, start the work in one step:

```
cairn handoff work 12 [-p api] [--tool codex]
```

It adds the task "SHOP-42 Rounded total" to the project's board (once) and prints the agent's first
prompt: the final spec revision, the contract, the decisions, the "yes, if" conditions and the
acceptance criteria, plus the `cairn agent new` command to paste it into. In cairn-desk, **Start
work** on the completed handoff adds the task and opens a conversation in the project chosen on the
Hub screen with that prompt typed in; you read it and send it.

A `verify` handoff is worked while it is open, because that work is the verification. Take it if it
went to your role (`cairn handoff take 13`), then `cairn handoff work 13`: the prompt asks the agent
to check each criterion and contract field, PASS or FAIL with evidence, and to change no code. You
read the result, then accept the verify handoff or send it back.

## Security

- **Two tokens per member.** Joining gives a person token (command line and UI) and an agent token
  (agent tools). The hub rejects person-only actions made with the agent token, and in `review` and
  `manual` handoffs every agent message. It does not stop a member who misuses their own person token:
  the hub is for a team that trusts its members.
- **Where the tokens are.** The agent token is in `hub/token.json` under the state directory
  (`~/.local/state/cairn/`), mode 0600: the agent tools (`cairn mcp`) read it. The person token goes to
  the OS keychain when there is one: the Secret Service through `secret-tool` on Linux (GNOME Keyring,
  KWallet; needs a desktop session), the macOS Keychain. An older `token.json` that still holds it is
  moved on the next person command. With no keychain (Windows for now, a server without a desktop
  session) the person token stays in `token.json`; `cairn hub status` says where it is.
- **Over SSH or headless.** The Secret Service needs your desktop session's bus: over SSH, from cron or
  from a tmux server started outside the desktop, the keychain is out of reach and person commands
  fail with a message that names the fix. Either reach the desktop keychain (`export
  DBUS_SESSION_BUS_ADDRESS=…` from the desktop session while it is unlocked), or keep the token in the
  file: run `cairn hub token --store file` once in the desktop session (cairn-desk: `cairn-desk hub
  token --store file`). The token then stays in `token.json` (0600), and a later desktop command does
  not move it back; `cairn hub token --store keychain` does. In the file, any program running as you,
  agents with a shell included, can read it.
- **What the split does and does not do.** It stops mistakes, and agents that only use their tools:
  an agent's tools never see the person token, and a draft cannot carry a person's action. It does
  not stop an agent that has an unrestricted shell as your OS user: such an agent can read the same
  keychain (`secret-tool lookup …` needs no extra prompt on an unlocked desktop) or the file, and act as
  you. Run agents with their sandbox or permission prompts on (claude's permission mode, codex's
  sandbox and approvals), and read what they want to run.
- **Tokens** are random 256-bit values. The hub stores only their SHA-256.
- **TLS** is required unless you pass `--insecure-http`.
- **Join** codes work once, for 24 hours. The hub allows 5 attempts per minute per address. With
  `--behind-proxy` the address is the last entry of `X-Forwarded-For`, so let your proxy set it; without
  that header all members share one limit.
- **Limits.** 1 MiB per request, 256 KiB per spec or contract.
- **On disk.** `--data` holds `members.json`, `handoffs/<id>.json` and `events.jsonl`, mode 0600. They
  are not encrypted. Protect the server and its backups like the specs they contain.
- **No reach into members' machines.** The hub only answers requests and sends events. Text from other
  members is cleaned before the terminal shows it, but treat it, like any spec, as input to review
  before your agent acts on it.
