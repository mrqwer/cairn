package view

// The terminal UI's own wording: key labels, the help screen, the footer
// and the frame's fixed sentences. Like every other sentence they live
// here, so the web's help and shortcuts say the same (spec §7).

// KeyHelp is one global key with what it does.
type KeyHelp struct{ Key, Label string }

// GlobalKeys are the keys every screen has (spec §7), in help order.
var GlobalKeys = []KeyHelp{
	{"1–8", "screen"},
	{"Tab / Shift-Tab", "next / previous screen"},
	{"j k ↑ ↓", "move"},
	{"g G", "top / bottom"},
	{"PgUp PgDn", "page"},
	{"Enter", "open detail"},
	{"Esc h", "back"},
	{ScrollKeys, ScrollLabel},
	{"[ ]", "previous / next tab"},
	{"/", "filter"},
	{"r", "refresh"},
	{"L", "command log"},
	{"?", "help"},
	{"q Ctrl-C", "quit"},
}

// Fixed sentences and labels of the terminal frame.
const (
	TooSmall        = "Make the window at least 80×24"
	ShowPrefix      = "show: "
	CommandLogTitle = "Command log"
	HelpTitle       = "Keys"
	HelpScreenKeys  = "Keys of this screen"
	HelpClose       = "Esc closes help"
	FooterFilter    = "/ filter"
	FooterSearch    = "/ search"
	FooterHelp      = "? help"
	FooterMore      = "n more"
	ServerLabel     = "server"
	MoreKey         = "n"
	NowLoading      = "loading…"
	WordWarn        = "warn"
	NotAvailable    = "(n/a)"
	ScrollKeys      = "J K"
	ScrollLabel     = "scroll the detail"
	TOMLKey         = "t"
	TOMLShowLabel   = "Show the TOML"
	TOMLHideLabel   = "Show the layout"
)

// RefreshCommand is the read command behind screen id (tab: its tab), the
// one r reloads: the CLI command that prints the same data.
func RefreshCommand(id ScreenID, tab string) string {
	switch id {
	case ScreenWorkspaces:
		return "cairn status"
	case ScreenTasks:
		switch tab {
		case TabConversations:
			return "cairn agents ls"
		case TabUsage:
			return FixUsage
		}
		return "cairn task ls"
	case ScreenKnowledge:
		return "cairn knowledge ls"
	case ScreenConfig:
		return "cairn config status"
	case ScreenHost:
		return "cairn host plan"
	case ScreenHistory:
		return FixHistory
	case ScreenDoctor:
		return FixDoctor
	case ScreenSettings:
		return FixSettings
	}
	return ""
}

// SearchCommand is what / runs on screen id: knowledge find on Knowledge
// (a read), "" elsewhere (an in-memory filter).
func SearchCommand(id ScreenID) string {
	if id == ScreenKnowledge {
		return "cairn knowledge find <words> --json"
	}
	return ""
}
