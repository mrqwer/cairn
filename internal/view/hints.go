package view

// hints are the prototype's sentences under the settings it shows, by the
// configuration key that holds each. The prototype's config and state
// directories and tmux socket are not configuration keys, so they have none.
var hints = map[string]string{
	"tasks.worktree_root": "Where tasks that ask for a worktree get one.",
}

// Hint is the sentence shown under setting key, or "" when the prototype
// shows none.
func Hint(key string) string { return hints[key] }
