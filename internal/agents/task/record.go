package task

import (
	"fmt"
	"strings"
)

// maxDraftFiles is how many changed files a draft lists before "and N more":
// the record is 120 words at most.
const maxDraftFiles = 10

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
}

func shortID(c string) string {
	f := strings.Fields(c)
	if len(f) == 0 || !isHex(f[0]) {
		return ""
	}
	if len(f[0]) > 7 {
		return f[0][:7]
	}
	return f[0]
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Draft is the skeleton of a finish record in the shape of the prototype
// (Goal, Changed, Decision, Verify, Links). Changed lists the real files
// of the diff and Links the branch, the commit range (commits oldest first,
// full or short ids) and the conversations. What cannot be known is left as
// a TODO marker: nothing is invented, and the gate refuses a record that
// still has one.
func Draft(t Task, changed, commits, convNames []string) string {
	var files []string
	for _, f := range changed {
		if f != "" && !strings.ContainsFunc(f, func(r rune) bool { return r < ' ' || r == 0x7f || r == ',' }) {
			files = append(files, f)
		}
	}
	ch := "TODO"
	if len(files) > 0 {
		ch = strings.Join(files[:min(len(files), maxDraftFiles)], ", ")
		if len(files) > maxDraftFiles {
			ch += fmt.Sprintf(" and %d more", len(files)-maxDraftFiles)
		}
	}
	links := []string{}
	if len(t.Repos) > 0 && t.Repos[0].Branch != "" {
		links = append(links, "branch "+t.Repos[0].Branch)
	}
	var ids []string
	for _, c := range commits {
		if s := shortID(c); s != "" {
			ids = append(ids, s)
		}
	}
	switch len(ids) {
	case 0:
	case 1:
		links = append(links, "commit "+ids[0])
	default:
		links = append(links, "commits "+ids[0]+".."+ids[len(ids)-1])
	}
	var names []string
	for _, n := range convNames {
		if n = oneLine(n); n != "" && len(names) < 3 {
			names = append(names, n)
		}
	}
	if len(names) > 0 {
		links = append(links, "conversations "+strings.Join(names, ", "))
	}
	lk := "TODO"
	if len(links) > 0 {
		lk = strings.Join(links, ", ")
	}
	return "Goal: TODO\nChanged: " + ch + "\nDecision: TODO\nVerify: TODO\nLinks: " + lk + "\n"
}

// Anchors are the files text refers to: path-like references, cleaned
// (no "./", no trailing "." or "/"), in order, without repeats and without
// the task's branch, URLs, or anything with a ".." part.
func Anchors(text, branch string) []string {
	var out []string
	seen := map[string]bool{}
	for _, ix := range refRe.FindAllStringIndex(text, -1) {
		m := text[ix[0]:ix[1]]
		if !strings.Contains(m, "/") || strings.HasSuffix(text[:ix[0]], "//") {
			continue
		}
		m = normRef(m)
		ok := m != "" && m != branch
		for _, seg := range strings.Split(m, "/") {
			if seg == "" || seg == "." || seg == ".." {
				ok = false
			}
		}
		if ok && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}
