package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

const (
	anchorCacheFile    = "anchors.json"
	anchorCacheVersion = 1
	maxAnchorCache     = 32 << 20
	maxAnchorEntries   = 100000
)

// cachedVerdict is one evaluated anchor. Repo is a hash of the repo path;
// Why is redacted like everything else in the cache.
type cachedVerdict struct {
	Repo     string `json:"repo"`
	Head     string `json:"head"`
	Branches string `json:"branches,omitempty"`
	State    string `json:"state"`
	Why      string `json:"why,omitempty"`
}

type anchorCache struct {
	Version int                      `json:"version"`
	Entries map[string]cachedVerdict `json:"entries"`
}

// anchorKey hashes (repo, HEAD, target, obj, at, range, sym, stale_lines):
// the cache never holds a note's target or symbol text.
func anchorKey(repo, head, repoRel string, a Anchor, staleLines int) string {
	h := sha256.Sum256([]byte(strings.Join([]string{repo, head, repoRel, a.Object, a.Commit,
		strconv.Itoa(a.Start), strconv.Itoa(a.End), a.Symbol, strconv.Itoa(staleLines)}, "\x00")))
	return hex.EncodeToString(h[:16])
}

func repoKey(repo string) string {
	h := sha256.Sum256([]byte(repo))
	return hex.EncodeToString(h[:8])
}

// loadAnchorCache reads anchors.json; a missing or unparsable one is empty.
func (s Store) loadAnchorCache() *anchorCache {
	c := &anchorCache{Version: anchorCacheVersion, Entries: map[string]cachedVerdict{}}
	if s.CacheDir == "" {
		return c
	}
	b, _, err := s.FS.ReadFileBeneath(s.CacheDir, anchorCacheFile, maxAnchorCache)
	if err != nil {
		return c
	}
	var got anchorCache
	if json.Unmarshal(b, &got) != nil || got.Version != anchorCacheVersion || got.Entries == nil {
		return c
	}
	return &got
}

// get is the cached verdict of key. An entry that depends on the local
// branches (pending, or at not yet in HEAD) holds only while their tips
// are unchanged.
func (c *anchorCache) get(key, branches string) (cachedVerdict, bool) {
	v, ok := c.Entries[key]
	if !ok || v.State == "" || (v.Branches != "" && v.Branches != branches) {
		return cachedVerdict{}, false
	}
	return v, true
}

// dropOtherHeads removes the entries of repo at another HEAD; called once
// per repo and evaluation before its puts.
func (c *anchorCache) dropOtherHeads(repo, head string) {
	rk := repoKey(repo)
	for k, e := range c.Entries {
		if e.Repo == rk && e.Head != head {
			delete(c.Entries, k)
		}
	}
}

// put records v; branches is the branch-tip fingerprint when v depends on it.
func (c *anchorCache) put(key, repo, head, branches string, v verdict) {
	if len(c.Entries) >= maxAnchorEntries {
		c.Entries = map[string]cachedVerdict{}
	}
	c.Entries[key] = cachedVerdict{Repo: repoKey(repo), Head: head, Branches: branches, State: v.state, Why: index.Redact(v.why)}
}

// saveAnchorCache writes anchors.json atomically under the write lock, and
// only when the lock is free: the cache is an optimisation, never a wait.
func (s Store) saveAnchorCache(c *anchorCache) {
	if s.CacheDir == "" || s.LockPath == "" {
		return
	}
	release, err := s.tryLock()
	if err != nil {
		return
	}
	defer release()
	if s.ensureCacheDir() != nil {
		return
	}
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	_ = s.FS.WriteAtomicBeneath(s.CacheDir, anchorCacheFile, b, 0o600)
}
