package view

// hints are the prototype's sentences under the settings it shows, by the
// configuration key that holds each (the host slider's included). The
// prototype's config and state directories and tmux socket are not
// configuration keys, so they have none.
var hints = map[string]string{
	"knowledge.root":             "Where notes are written. Point it at an existing vault if you have one.",
	"tasks.worktree_root":        "Where tasks that ask for a worktree get one.",
	"host.sleep.hibernate_after": "Default 15. Shorter means less battery used while the lid is closed.",
}

// Hint is the sentence shown under setting key, or "" when the prototype
// shows none.
func Hint(key string) string { return hints[key] }
