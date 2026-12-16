package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// nativeUndo is one native op to invert in the undo hook's Native step.
type nativeUndo struct {
	n  native
	op Op
}

// secretRefusal is why a native op cannot be undone, decided before any
// trust question: the value before the event held a secret, so it was
// never recorded and approving cannot bring it back ("" when it was).
func secretRefusal(op Op) string {
	if op.Ownership != "native" || op.Native == nil || !op.BeforeExists {
		return ""
	}
	if len(op.Native.BeforeValue) > 0 && argvSafe(op.Native.BeforeValue) {
		return ""
	}
	return ui.SafeLine(op.Path+" "+op.Key) + ": its earlier value held a literal secret, so cairn did not record it and cannot put it back; restore it with " +
		ui.SafeLine(op.Native.Tool) + "'s own command by hand"
}

// nativeRestoresExec reports whether undoing a native op puts executable
// content back: an MCP server with a command (or a value not recorded),
// an enabled plugin. A plugin that was installed but disabled is put back
// disabled: nothing of it runs.
func nativeRestoresExec(op Op) bool {
	if op.Native == nil || len(op.Native.BeforeValue) == 0 {
		return true
	}
	var v map[string]any
	if json.Unmarshal(op.Native.BeforeValue, &v) != nil {
		return true
	}
	_, ref, _ := parsePolicy(op.Item)
	r, err := ParseRef(ref)
	switch {
	case err != nil:
		return true
	case r.Kind == KindPlugin:
		return v["enabled"] != false
	case r.Kind == KindMCP:
		_, cmd := v["command"]
		return cmd
	}
	return true
}

// undoNative decides one native op of an undo (it runs nothing): the value
// at the op's after state is to be put back (returned), at the before
// state it is done, anything else is a conflict. refused is set when the
// earlier value was not recorded (it held a secret).
func (u *undoer) undoNative(op Op) (todo *nativeUndo, state, refused string, err error) {
	if op.Native == nil {
		return nil, "", "", fmt.Errorf("%s: native op without its native record", ui.SafeLine(op.Path))
	}
	_, ref, _ := parsePolicy(op.Item)
	r, perr := ParseRef(ref)
	if perr != nil || r.ID != op.Native.ID {
		return nil, "", "", fmt.Errorf("%s: native op of an unknown item", ui.SafeLine(op.Path))
	}
	n, err := nativeTargetFor(u.e, u.ds, op.Native.Tool, r.Kind, op.Native.ID, op.Path, op.Key)
	if err != nil {
		return nil, "", "", err
	}
	if _, serr := os.Stat(n.rb.Base); serr != nil {
		return nil, "", "", fmt.Errorf("%w: base directory %s does not exist; is the volume mounted?", history.ErrRootMissing, ui.SafeLine(n.rb.Base))
	}
	v, present, _, _, st, _ := n.read()
	if st != "" {
		return nil, undoConflict, "", nil
	}
	h := valueHashOf(v, present)
	at := func(exists bool, hash string) bool {
		if !exists {
			return n.gone(v, present)
		}
		return present && h != "" && h == hash
	}
	if !at(op.AfterExists, op.AfterHash) {
		if at(op.BeforeExists, op.BeforeHash) {
			return nil, undoDone, "", nil
		}
		return nil, undoConflict, "", nil
	}
	if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
		return nil, undoDone, "", nil
	}
	if msg := secretRefusal(op); msg != "" {
		return nil, "", msg, nil
	}
	return &nativeUndo{n: n, op: op}, undoWrite, "", nil
}

// run inverts one native op with the tool's commands (each bounded by
// nativeTimeout, all of one undo by ctx's budget) and reads the result
// back: the earlier value exactly (a disabled plugin stays disabled).
func (nu nativeUndo) run(ctx context.Context) error {
	n, op := nu.n, nu.op
	label := ui.SafeLine(op.Path + "#" + op.Key)
	// The value there now (the event's after value, checked when planned):
	// put back when the earlier value cannot be added, so the target stays
	// as the event left it and the undo can be retried.
	cur, curOK, _, _, _, _ := n.read()
	if op.AfterExists {
		if err := n.remove(ctx); err != nil {
			return fmt.Errorf("%s: %s", label, err.Error())
		}
	}
	if op.BeforeExists {
		dec := json.NewDecoder(bytes.NewReader(op.Native.BeforeValue))
		dec.UseNumber()
		var before any
		if err := dec.Decode(&before); err != nil {
			return fmt.Errorf("%s: unreadable earlier value", label)
		}
		if err := n.put(ctx, before); err != nil {
			msg := label + ": " + err.Error()
			if op.AfterExists && curOK {
				if perr := n.put(context.WithoutCancel(ctx), cur); perr != nil {
					msg += "; putting the present value back failed too: " + perr.Error()
				} else {
					msg += "; the present value was put back, run cairn undo again to retry"
				}
			}
			return fmt.Errorf("%s", msg)
		}
	}
	v, present, _, _, st, why := n.read()
	switch {
	case st != "":
		return fmt.Errorf("%s: %s", label, why)
	case op.BeforeExists && (!present || ValueHash(v) != op.BeforeHash):
		return fmt.Errorf("%s: %s", label, StateNativeMismatch+": the tool's file does not hold the earlier value")
	case !op.BeforeExists && !n.gone(v, present):
		return fmt.Errorf("%s: %s", label, StateNativeMismatch+": still present after the remove")
	}
	return nil
}
