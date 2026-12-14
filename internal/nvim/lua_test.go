package nvim

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeCairn answers from $FAKE_DIR/<arg1>_<arg2>.{err,out,exit} and records
// each call. The stdin of knowledge add is saved to $FAKE_DIR/stdin first;
// only then is the argv (arguments separated by \x1f, one call per line)
// added to $FAKE_LOG, by writing a new copy and renaming it over the log. A
// spec that sees the call in the log therefore also sees its stdin, even
// with the delay below between the two (it used to fail the note spec).
const fakeCairn = `#!/bin/sh
# The key is the first two arguments, skipping a "--" (plan -- api: plan_api).
k2="$2"; if [ "$k2" = "--" ]; then k2="$3"; fi
key="$1_$k2"
if [ "$1" = knowledge ] && [ "$2" = add ]; then
  cat > "$FAKE_DIR/stdin.tmp.$$" && mv "$FAKE_DIR/stdin.tmp.$$" "$FAKE_DIR/stdin"
  sleep 0.05
fi
pwd > "$FAKE_DIR/cwd"
tmp="$FAKE_LOG.tmp.$$"
{ cat "$FAKE_LOG" 2>/dev/null; for a in "$@"; do printf '%s\037' "$a"; done; printf '\n'; } > "$tmp" && mv "$tmp" "$FAKE_LOG"
# The answer is taken when the call starts, so a later answer for the same
# key does not leak into a call that is still sleeping.
ans="$FAKE_DIR/.answer.$$"
mkdir "$ans"
for ext in out err exit sleep; do
  if [ -f "$FAKE_DIR/$key.$ext" ]; then cp "$FAKE_DIR/$key.$ext" "$ans/$ext"; fi
done
if [ -f "$ans/sleep" ]; then sleep "$(cat "$ans/sleep")"; fi
if [ -f "$ans/err" ]; then cat "$ans/err" >&2; fi
if [ -f "$ans/out" ]; then cat "$ans/out"; fi
code=0
if [ -f "$ans/exit" ]; then code="$(cat "$ans/exit")"; fi
rm -rf "$ans"
exit "$code"
`

// TestLua runs each testdata/*_spec.lua in a headless Neovim with no user
// config (--clean -u NONE), the plugin directory first on the runtimepath
// and a fake cairn first on PATH. HOME and every XDG directory are
// temporary.
func TestLua(t *testing.T) {
	nv, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("nvim not installed")
	}
	rtp, err := filepath.Abs(filepath.Join("..", "..", "nvim"))
	if err != nil {
		t.Fatal(err)
	}
	harness, err := filepath.Abs(filepath.Join("testdata", "harness.lua"))
	if err != nil {
		t.Fatal(err)
	}
	specs, err := filepath.Glob(filepath.Join("testdata", "*_spec.lua"))
	if err != nil || len(specs) == 0 {
		t.Fatalf("specs: %v %v", specs, err)
	}
	for _, spec := range specs {
		spec, _ := filepath.Abs(spec)
		t.Run(strings.TrimSuffix(filepath.Base(spec), "_spec.lua"), func(t *testing.T) {
			tmp := t.TempDir()
			bin := filepath.Join(tmp, "bin")
			fake := filepath.Join(tmp, "fake")
			for _, d := range []string{bin, fake, filepath.Join(tmp, "home"), filepath.Join(tmp, "work")} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(bin, "cairn"), []byte(fakeCairn), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(nv, "--headless", "--clean", "-u", "NONE", "-i", "NONE", "-n",
				"--cmd", "set rtp^="+rtp, "-l", harness, spec)
			cmd.Dir = filepath.Join(tmp, "work")
			cmd.Env = []string{
				"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin",
				"HOME=" + filepath.Join(tmp, "home"),
				"XDG_CONFIG_HOME=" + filepath.Join(tmp, "config"),
				"XDG_STATE_HOME=" + filepath.Join(tmp, "state"),
				"XDG_DATA_HOME=" + filepath.Join(tmp, "data"),
				"XDG_CACHE_HOME=" + filepath.Join(tmp, "cache"),
				"XDG_RUNTIME_DIR=" + filepath.Join(tmp, "run"),
				"TMPDIR=" + tmp,
				"FAKE_LOG=" + filepath.Join(tmp, "calls.log"),
				"FAKE_DIR=" + fake,
				"TEST_TMP=" + tmp,
				"TEST_RTP=" + rtp,
			}
			done := make(chan struct{})
			var out []byte
			var runErr error
			go func() {
				out, runErr = cmd.CombinedOutput()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Fatalf("nvim timed out\n%s", out)
			}
			if runErr != nil {
				t.Fatalf("spec failed: %v\n%s", runErr, out)
			}
			if !strings.Contains(string(out), "SPEC OK") {
				t.Fatalf("spec did not finish:\n%s", out)
			}
		})
	}
}
