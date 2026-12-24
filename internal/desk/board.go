package desk

// Task is one board task as the UI sees it.
type Task struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// Board is the project board (tasks + notes) keyed by project id, backed by
// the shared internal/board (boardstore.go).
type Board interface {
	Tasks(key string) ([]Task, error)
	Add(key, title string) (Task, error)
	SetStatus(key, id, status string) error
	Remove(key, id string) error
	Notes(key string) (string, error)
	SetNotes(key, notes string) error
}
