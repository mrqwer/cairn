package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestJSScreensNav runs testdata/screens_nav.mjs over js/nav.js: a screen
// added to screens.js gets its rail item, g jump and palette entry, a
// module gate hides them, and a g key taken twice throws. It needs node,
// which is no dependency of the build: without it the test skips.
func TestJSScreensNav(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := filepath.Join(t.TempDir(), "nav.mjs")
	if err := os.WriteFile(js, mustStatic("js/nav.js"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "screens_nav.mjs"), js)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nav.js: %v\n%s", err, out)
	}
}

// TestScreenJumpsUnique: the g keys (jump: { key: … }) of the screens in
// screens.js differ from each other and from the built-in ones
// (BUILTIN_JUMPS in keys.js); each screen with a jump has a hash and a
// rail item (a getter when it shows only after a first visit); home, conversations, accounts and history have one. Any
// number of other screens may.
func TestScreenJumpsUnique(t *testing.T) {
	keyRE := regexp.MustCompile(`\bjump: \{ key: '([^']+)'`)
	builtin := regexp.MustCompile(`(?ms)^export const BUILTIN_JUMPS = \{(.*?) \};$`).FindStringSubmatch(string(mustStatic("js/keys.js")))
	if builtin == nil {
		t.Fatal("keys.js: no BUILTIN_JUMPS")
	}
	taken := map[string]string{}
	for _, m := range regexp.MustCompile(`\b([a-z]): \(\) =>`).FindAllStringSubmatch(builtin[1], -1) {
		taken[m[1]] = "keys.js"
	}
	if len(taken) != 5 { // g, d, i, t, s; g c went to the Harness screen (spec §3.3); g i is Needs you
		t.Fatalf("built-in jumps: %v", taken)
	}
	core := map[string]bool{"js/home.js": false, "js/conversations.js": false, "js/accounts.js": false, "js/history.js": false}
	for _, s := range regexp.MustCompile(`export \{ default as \w+ \} from '\./([\w.-]+)'`).FindAllStringSubmatch(string(mustStatic("js/screens.js")), -1) {
		f := "js/" + s[1]
		src := string(mustStatic(f))
		for _, m := range keyRE.FindAllStringSubmatch(src, -1) {
			if _, ok := core[f]; ok {
				core[f] = true
			}
			if was, ok := taken[m[1]]; ok {
				t.Errorf("g %s: %s and %s", m[1], was, f)
			}
			taken[m[1]] = f
			if !strings.Contains(src, "  hash: '#/") || !strings.Contains(src, "  rail: { label: ") && !strings.Contains(src, "  get rail() {") {
				t.Errorf("%s: a jump without a hash or a rail item", f)
			}
		}
	}
	for f, ok := range core {
		if !ok {
			t.Errorf("%s: no g jump", f)
		}
	}
}

// TestScreensRouteChat: #/c/<id> resolves to the chat screen (view chat,
// tab chat; /screen its Screen tab), through nav.js's chatRoute, which
// chat.js names as its route and screens.js exports as the view "chat".
func TestScreensRouteChat(t *testing.T) {
	if !strings.Contains(string(mustStatic("js/screens.js")), "export { default as chat } from './chat.js';") {
		t.Fatal("screens.js does not export chat")
	}
	if !strings.Contains(string(mustStatic("js/chat.js")), "  route: chatRoute,") {
		t.Fatal("chat.js does not route by chatRoute")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := filepath.Join(t.TempDir(), "nav.mjs")
	if err := os.WriteFile(js, mustStatic("js/nav.js"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "screens_route.mjs"), js)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("chatRoute: %v\n%s", err, out)
	}
}

// TestLastHashNoQuery: the screen kept in localStorage for the next start
// is the hash path only (testdata/last_hash.mjs over nav.js with node);
// router.js stores and restores it through lastHash.
func TestLastHashNoQuery(t *testing.T) {
	router := string(mustStatic("js/router.js"))
	if !strings.Contains(router, "store.setItem('cairn.last', lastHash(location.hash))") || !strings.Contains(router, "lastHash(store.getItem('cairn.last')") {
		t.Error("router.js does not store and restore the screen through lastHash")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := filepath.Join(t.TempDir(), "nav.mjs")
	if err := os.WriteFile(js, mustStatic("js/nav.js"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "last_hash.mjs"), js)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("lastHash: %v\n%s", err, out)
	}
}
