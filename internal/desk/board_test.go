//go:build !windows

package desk

import "testing"

func TestBoardCRUD(t *testing.T) {
	ts := newServer(t)
	p := ts.addProject()
	base := "/api/projects/" + p.ID + "/board"
	var b struct {
		Available bool
		Tasks     []Task
		Notes     string
	}
	ts.must(200, "GET", base, nil, &b)
	if !b.Available || len(b.Tasks) != 0 || b.Notes != "" {
		t.Fatalf("empty board = %+v", b)
	}
	var tk Task
	ts.must(201, "POST", base+"/tasks", map[string]string{"title": " write spec "}, &tk)
	if tk.ID != "1" || tk.Title != "write spec" || tk.Status != "todo" {
		t.Fatalf("task = %+v", tk)
	}
	ts.must(400, "POST", base+"/tasks", map[string]string{"title": ""}, nil)
	ts.must(204, "POST", base+"/tasks/1", map[string]string{"status": "doing"}, nil)
	ts.must(400, "POST", base+"/tasks/1", map[string]string{"status": "bogus"}, nil)
	ts.must(400, "POST", base+"/tasks/9", map[string]string{"status": "done"}, nil)
	ts.must(204, "PUT", base+"/notes", map[string]string{"notes": "# notes\n"}, nil)
	ts.must(200, "GET", base, nil, &b)
	if len(b.Tasks) != 1 || b.Tasks[0].Status != "doing" || b.Notes != "# notes\n" {
		t.Fatalf("board = %+v", b)
	}
	ts.must(204, "DELETE", base+"/tasks/1", nil, nil)
	ts.must(404, "DELETE", base+"/tasks/1", nil, nil)
	ts.must(404, "GET", "/api/projects/nope/board", nil, nil)
}
