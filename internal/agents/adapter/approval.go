package adapter

import (
	"fmt"
	"regexp"
)

// alwaysAllow matches an option label that grants more than this one
// call: "always allow", "don't ask again", "for the session", "allow all
// edits", "permanently", "every time". cairn never presses such an option.
var alwaysAllow = regexp.MustCompile(`(?i)always|don'?t ask|do not ask|never ask|ask again|session|remember|all edits|for all|for this project|permanent|every ?time|auto-?accept|bypass|from now on|trust`)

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
	"Approve for session",
	"Yes, permanently",
	"Yes, for all files",
	"Yes, every time",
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
		if ap.QuestionRegex != "" || len(ap.FooterRegex) > 0 || ap.Approve || len(ap.ApproveKeys) > 0 || ap.ApproveOption != "" || len(ap.DenyKeys) > 0 || ap.InputPrompt != "" || ap.InputRule {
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
	if ap.QuestionRegex != "" {
		compile("question_regex", ap.QuestionRegex)
	}
	for i, re := range ap.FooterRegex {
		compile(fmt.Sprintf("footer_regex[%d]", i), re)
	}
	if ap.InputPrompt != "" {
		compile("input_prompt", ap.InputPrompt)
	} else if ap.InputRule {
		add("input_rule", "needs input_prompt")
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

// LineRegexp compiles re to match one whole line ("" never matches).
func LineRegexp(re string) (*regexp.Regexp, error) {
	if re == "" {
		return regexp.MustCompile(`$.^`), nil
	}
	return regexp.Compile(`^(?:` + re + `)$`)
}
