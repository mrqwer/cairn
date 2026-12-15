package adapter

import (
	"fmt"
	"regexp"
)

// alwaysAllow matches an option label that grants more than this one
// call: "always allow", "don't ask again", "for this session", "allow all
// edits", "auto-accept". cairn never presses such an option.
var alwaysAllow = regexp.MustCompile(`(?i)always|don'?t ask|do not ask|never ask|ask again|this session|remember|all edits|for this project|auto-?accept|bypass|from now on`)

// AlwaysAllowLabel reports whether an option label reads as a standing
// permission (more than this one call).
func AlwaysAllowLabel(label string) bool { return alwaysAllow.MatchString(label) }

// alwaysLabels are standing-permission option labels of real tools; an
// approve_option matching any of them is a load error.
var alwaysLabels = []string{
	"2. Yes, and don't ask again for git status commands in /home/u/src",
	"2. Yes, allow all edits during this session (shift+tab)",
	"2. Yes, and don't ask again for this command (a)",
	"Always allow",
	"Yes, always",
	"Yes, and remember",
	"Yes, for this session",
	"Allow all edits",
}

// validateApproval checks the [approval] table: every regex compiles, the
// approve keys press one option digit (optionally then Enter), the
// approve option cannot match a standing-permission label, and deny is
// Escape only.
func (a Adapter) validateApproval() []FieldError {
	ap := a.Approval
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{"approval." + f, m}) }
	if !a.HasApproval() {
		if len(ap.CommandRegex) > 0 || len(ap.ApproveKeys) > 0 || ap.ApproveOption != "" || len(ap.DenyKeys) > 0 || ap.InputPrompt != "" {
			add("prompt_regex", "required when [approval] is set")
		}
		return errs
	}
	compile := func(f, re string) *regexp.Regexp {
		r, err := regexp.Compile(re)
		if err != nil {
			add(f, err.Error())
		}
		return r
	}
	compile("prompt_regex", ap.PromptRegex)
	for i, re := range ap.CommandRegex {
		if r := compile(fmt.Sprintf("command_regex[%d]", i), re); r != nil && r.SubexpIndex("cmd") < 0 {
			add(fmt.Sprintf("command_regex[%d]", i), `needs a group named "cmd"`)
		}
	}
	if ap.InputPrompt != "" {
		compile("input_prompt", ap.InputPrompt)
	}
	k := ap.ApproveKeys
	digit := len(k) > 0 && len(k[0]) == 1 && k[0][0] >= '1' && k[0][0] <= '9'
	if !digit || len(k) > 2 || (len(k) == 2 && k[1] != "Enter") {
		add("approve_keys", fmt.Sprintf(`must be one option digit, optionally followed by "Enter" (e.g. ["1"]), got %q`, k))
	}
	if ap.ApproveOption == "" {
		add("approve_option", "required: the label of the option the approve keys press")
	} else if r := compile("approve_option", ap.ApproveOption); r != nil {
		for _, l := range alwaysLabels {
			if r.MatchString(l) {
				add("approve_option", fmt.Sprintf("matches the standing-permission label %q: cairn approves one call only", l))
				break
			}
		}
	}
	if len(ap.DenyKeys) != 1 || ap.DenyKeys[0] != "Escape" {
		add("deny_keys", fmt.Sprintf(`must be ["Escape"], got %q`, ap.DenyKeys))
	}
	return errs
}
