package webui

import (
	"html/template"
	"io"
)

// Caps is what a server behind the frontend can do; GET /ui/state carries
// it as "caps" and the page hides what a server lacks. Each true bool is
// also a module of the rail (js/nav.js): a screen whose rail names module
// "history" shows only where caps.history is true.
type Caps struct {
	// Screen: a conversation's pane as text (the Screen tab, /ui/screen).
	Screen bool `json:"screen"`
	// Keys: raw keys into a pane (/ui/keys).
	Keys bool `json:"keys"`
	// Tmux: projects are tmux sessions (open, plan, apply, windows,
	// doctor, the classic pages).
	Tmux bool `json:"tmux"`
	// Approvals: /ui/chat lists a conversation's open permission requests
	// and the chat shows each as a card to allow or deny.
	Approvals bool `json:"approvals_cards"`
	// Queue: /ui/chat lists the messages waiting for a conversation's
	// turn to end, which the chat shows, drops and moves (/ui/queue/…).
	Queue bool `json:"queue"`
	// Hub: the team hub's inbox at /api/hub.
	Hub bool `json:"hub"`
	// History: cairn's recorded changes (undo); Harness: the harness view.
	History bool `json:"history"`
	Harness bool `json:"harness"`
	// Desk: projects are folders added on the page; the desk's settings,
	// hub join and Start work.
	Desk bool `json:"desk"`
	// Usage: plan usage of the accounts (/ui/usage has a source).
	Usage bool `json:"usage"`
	// Actions are the action ids the server runs (/ui/action/{id}); nil:
	// every one.
	Actions []string `json:"actions,omitempty"`
}

// Shell is the data of the app's page (GET /): no data of the app, the
// first /ui/state fills it.
type Shell struct {
	Theme, CSRF string
	ReadOnly    bool
	// Classic links the classic pages when the app does not load.
	Classic bool
}

var shellTmpl = template.Must(template.New("app").Parse(`<!DOCTYPE html>
<html lang="en" data-theme="{{.Theme}}"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="theme-color" content="#0f0f0f">
<link rel="manifest" href="/manifest.webmanifest">
<link rel="apple-touch-icon" href="{{.Touch}}">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="cairn-csrf" content="{{.CSRF}}">
<meta name="cairn-readonly" content="{{.ReadOnly}}">
<title>cairn</title>
<link rel="icon" href="{{.Icon}}">
<link rel="stylesheet" href="{{.CSS}}">
<link rel="stylesheet" href="{{.HubCSS}}">
<script defer src="{{.HubJS}}"></script>
<script type="module" src="{{.JS}}"></script>
</head><body><div id="app" class="app"><div class="boot"><span>cairn</span>
{{if .Classic}}<p class="bootfail">cairn did not load. <a href="">Reload</a>, or use the classic pages: <a href="/workspaces">workspaces</a>.</p></div></div>
<noscript><p class="noscript">The app needs JavaScript. The classic pages work without it: <a href="/workspaces">workspaces</a>.</p></noscript>
{{else}}<p class="bootfail">cairn did not load. <a href="">Reload</a>.</p></div></div>
<noscript><p class="noscript">The app needs JavaScript.</p></noscript>
{{end}}</body></html>
`))

type shellData struct {
	Shell
	Icon, Touch, CSS, JS, HubCSS, HubJS string
}

// WriteShell writes the app's page.
func WriteShell(w io.Writer, s Shell) error {
	return shellTmpl.Execute(w, shellData{Shell: s, Icon: Path("cairn.svg"), Touch: Path("icon-192.png"), CSS: Path("app.css"),
		JS: Path("app.js"), HubCSS: Path("hub/inbox.css"), HubJS: Path("hub/inbox.js")})
}
