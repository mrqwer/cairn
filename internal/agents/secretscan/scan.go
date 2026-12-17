// Package secretscan finds secrets (API keys, tokens, private keys) that
// leaked into agent transcripts: cairn doctor secrets. It only reads
// transcripts. Its cache holds line numbers, rule names and hashes, never
// a secret or a part of one; a finding is masked when it is shown.
package secretscan

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// Hit is one secret in a transcript as the cache keeps it: the line
// (from 1), the byte offset where that line starts, the rule, and a hash
// of the secret that tells hits apart.
type Hit struct {
	Line int    `json:"line"`
	Off  int64  `json:"off"`
	Rule string `json:"rule"`
	Hash string `json:"hash"`
}

// Finding is a hit as shown: its secret masked (index.MaskSecret).
type Finding struct {
	Line   int    `json:"line"`
	Rule   string `json:"rule"`
	Masked string `json:"masked"`
}

// entry is what the cache knows of one transcript: its size and mtime
// when scanned, how far complete lines were scanned (Offset, Lines), a
// hash of the bytes just before Offset (Seam: a file rewritten in place is
// scanned again), and the hits in those lines.
type entry struct {
	Size   int64  `json:"size"`
	Mod    int64  `json:"mod"`
	Offset int64  `json:"offset"`
	Lines  int    `json:"lines"`
	Seam   string `json:"seam"`
	Hits   []Hit  `json:"hits,omitempty"`
}

// Cache is the scan cache: one entry per transcript path, scanned again
// only from where the last scan stopped.
type Cache struct {
	path    string
	Version string            `json:"version"`
	Files   map[string]*entry `json:"files"`
}

// LoadCache reads the cache at path; a missing, broken or older cache is
// an empty one.
func LoadCache(path string) *Cache {
	c := &Cache{path: path}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, c) == nil && c.Version == index.SecretsVersion && c.Files != nil {
		return c
	}
	return &Cache{path: path, Version: index.SecretsVersion, Files: map[string]*entry{}}
}

// Save replaces the cache file (mode 0600) with c.
func (c *Cache) Save() error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".secrets-scan-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}

// Prune drops the entries of transcripts not in listed (archived and
// purged, or moved), unless partial: a scan that stopped early or saw
// only some conversations does not know the rest are gone.
func (c *Cache) Prune(listed map[string]bool, partial bool) {
	if partial {
		return
	}
	for p := range c.Files {
		if !listed[p] {
			delete(c.Files, p)
		}
	}
}

// seamLen is how many bytes before the scanned offset Seam hashes.
const seamLen = 256

// ErrUnfinished is ScanUntil's error when its deadline passed before the
// end of the file: the hits so far are returned and cached, and the next
// scan goes on from the last line read.
var ErrUnfinished = errors.New("scan not finished")

// Scan returns the hits in the transcript at path, reading only what was
// appended since the last scan (all of it when the file shrank, was
// rewritten, or is not in the cache). A last line without its newline is
// scanned every time and not cached: it may still be written.
func (c *Cache) Scan(path string) ([]Hit, error) { return c.ScanUntil(path, time.Time{}) }

// ScanUntil is Scan that stops at deadline (zero: none), checked between
// lines: it then returns the hits of the lines read and ErrUnfinished.
func (c *Cache) ScanUntil(path string, deadline time.Time) ([]Hit, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			delete(c.Files, path)
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	size, mod := st.Size(), st.ModTime().UnixNano()
	e := c.Files[path]
	if e != nil && e.Size == size && e.Mod == mod && e.Offset == size {
		return e.Hits, nil
	}
	if e == nil || size < e.Offset || seam(f, e.Offset) != e.Seam {
		e = &entry{}
	}
	hits := slices.Clone(e.Hits)
	if _, err := f.Seek(e.Offset, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(f, 64<<10)
	off, lines := e.Offset, e.Lines
	var tail []Hit
	for {
		if !deadline.IsZero() && time.Now().After(deadline) {
			c.Files[path] = &entry{Size: size, Mod: mod, Offset: off, Lines: lines, Seam: seam(f, off), Hits: hits}
			return slices.Clip(hits), ErrUnfinished
		}
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			complete := line[len(line)-1] == '\n'
			n := lines + 1
			for _, s := range ScanLine(line) {
				h := Hit{Line: n, Off: off, Rule: s.Rule, Hash: hashOf(s.Value)}
				if complete {
					hits = append(hits, h)
				} else {
					tail = append(tail, h)
				}
			}
			if complete {
				off += int64(len(line))
				lines = n
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	c.Files[path] = &entry{Size: size, Mod: mod, Offset: off, Lines: lines, Seam: seam(f, off), Hits: hits}
	return append(slices.Clip(hits), tail...), nil
}

// seam hashes the seamLen bytes before off in f ("" when they cannot be read).
func seam(f *os.File, off int64) string {
	start := max(0, off-seamLen)
	b := make([]byte, off-start)
	if _, err := f.ReadAt(b, start); err != nil {
		return ""
	}
	return hashOf(string(b))
}

// hashOf is a short hash of v: enough to tell secrets apart, too short to
// stand for one.
func hashOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:8])
}

// Show reads the lines of hits back from the transcript at path and
// returns them masked. A hit whose line changed since it was found shows
// "(changed since the scan)".
func Show(path string, hits []Hit) ([]Finding, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	out := make([]Finding, 0, len(hits))
	for _, h := range hits {
		masked := "(changed since the scan)"
		if line, err := readLine(f, h.Off); err == nil {
			for _, s := range ScanLine(line) {
				if s.Rule == h.Rule && hashOf(s.Value) == h.Hash {
					masked = index.MaskSecret(s.Value)
					break
				}
			}
		}
		out = append(out, Finding{Line: h.Line, Rule: h.Rule, Masked: masked})
	}
	return out, nil
}

// readLine is the line of f that starts at off.
func readLine(f *os.File, off int64) ([]byte, error) {
	r := bufio.NewReader(io.NewSectionReader(f, off, 1<<62))
	line, err := r.ReadBytes('\n')
	if err == io.EOF && len(line) > 0 {
		err = nil
	}
	return line, err
}

// ScanLine finds the secrets in one transcript line. A JSON line is
// decoded and its strings scanned, each after its key (so "api_key":
// "…" gives a generic secret its context), skipping fields that are ids,
// signatures, encrypted reasoning and inline images; another line is
// scanned as text. The same secret twice on a line is one hit.
func ScanLine(line []byte) []index.Secret {
	line = bytes.TrimRight(line, "\r\n")
	if len(index.FindSecrets(string(line))) == 0 {
		return nil // the raw line finds every secret its strings hold, and more
	}
	var v any
	if json.Unmarshal(line, &v) != nil {
		return dedupe(index.FindSecrets(string(line)))
	}
	var out []index.Secret
	walk(v, "", &out)
	return dedupe(out)
}

// noiseKeys hold ids, signatures and encrypted blobs: random by design.
var noiseKeys = map[string]bool{
	"signature": true, "encrypted_content": true, "uuid": true, "parentUuid": true, "leafUuid": true,
	"requestId": true, "sessionId": true, "id": true, "tool_use_id": true, "call_id": true,
}

func walk(v any, key string, out *[]index.Secret) {
	switch x := v.(type) {
	case string:
		if key != "" {
			x = key + ": " + x
		}
		*out = append(*out, index.FindSecrets(x)...)
	case []any:
		for _, e := range x {
			walk(e, key, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		image := x["type"] == "base64"
		for _, k := range keys {
			if noiseKeys[k] || image && k == "data" {
				continue
			}
			walk(x[k], k, out)
		}
	}
}

func dedupe(ss []index.Secret) []index.Secret {
	seen := map[string]bool{}
	return slices.DeleteFunc(ss, func(s index.Secret) bool {
		k := s.Rule + "\x00" + s.Value
		if seen[k] {
			return true
		}
		seen[k] = true
		return false
	})
}

// GitRoot is the root of the git work tree holding path ("" when none):
// the nearest directory above it with a .git entry. A transcript there
// may be committed.
func GitRoot(path string) string {
	for dir := filepath.Dir(path); ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
