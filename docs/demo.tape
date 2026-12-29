# The README's demo (spec v3 §9.4), recorded with vhs:
#
#   vhs docs/demo.tape        # writes docs/img/demo-terminal.gif (the README hero)
#
# Only made-up data shows: cairn system demo builds a throw-away home in
# $TMPDIR (120 claude and 30 codex conversations in 6 repositories, two
# claude accounts, stand-in tools with no model and no network) on a tmux
# server of its own, and removes it when the session ends. Needs cairn and
# tmux on PATH. The browser stills (laptop and phone width) are the
# screenshots of TestDemoShots (CAIRN_DEMO_SHOTS=docs/img); Stats is v3.1.

Output docs/img/demo-terminal.gif
Require cairn
Require tmux

Set Shell "bash"
Set FontSize 15
Set Width 1320
Set Height 780
Set Padding 12
# the owner palette of the web app (internal/webui/static/app.css)
Set TypingSpeed 70ms
Set Theme { "background": "#0f0f0f", "foreground": "#c5c7cb", "cursor": "#e0e0e0", "selection": "#303030", "black": "#161616", "red": "#eb6f92", "green": "#8fc98a", "yellow": "#f6c177", "blue": "#7fa7bd", "magenta": "#7fa7bd", "cyan": "#7fa7bd", "white": "#c5c7cb", "brightBlack": "#9aa1aa", "brightRed": "#eb6f92", "brightGreen": "#8fc98a", "brightYellow": "#f6c177", "brightBlue": "#7fa7bd", "brightMagenta": "#7fa7bd", "brightCyan": "#7fa7bd", "brightWhite": "#e0e0e0" }

Hide
Type "export PS1='$ '; clear" Enter
Show

# 1. Home: what needs you first (a permission prompt), what works, repos.
Type "cairn system demo" Sleep 400ms Enter
Sleep 9s

# 2. y approves the prompt once; Y confirms what the row showed.
Type "y" Sleep 1s
Type "Y" Sleep 2.5s

# 3. / searches every conversation; Enter resumes the match in its repo.
Type "/flaky" Sleep 1.5s
Enter Sleep 2s
Type "run it ten times" Sleep 300ms Enter Sleep 2.5s
# back to cairn (tmux: last session)
Ctrl+B Type "L" Sleep 2s
Escape Sleep 500ms

# 4. a continues a conversation on another account (claude main is at 92%);
# the form already offers work, the account with room.
Type "a" Sleep 2s
Enter Sleep 3s

# 5. Leaving removes the demo.
Type "q" Sleep 2s
