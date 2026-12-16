package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/keychain"
)

// ClaudeURL is the endpoint Claude Code's /usage asks.
const ClaudeURL = "https://api.anthropic.com/api/oauth/usage"

// Bounds of the files and answers read.
const (
	maxCredentials = 64 << 10
	maxMeta        = 32 << 20
	maxAnswer      = 1 << 20
)

type claudeCreds struct {
	OAuth struct {
		AccessToken      string  `json:"accessToken"`
		ExpiresAt        float64 `json:"expiresAt"`
		SubscriptionType string  `json:"subscriptionType"`
	} `json:"claudeAiOauth"`
}

// claude fills a from the usage endpoint, asked with the account's token.
func (f Fetcher) claude(ctx context.Context, t Target, a *Account) {
	a.Email = claudeEmail(t)
	b, err := ReadPrivate(filepath.Join(t.Dir, ".credentials.json"), maxCredentials, true)
	if loggedOut(err) && f.goos() == "darwin" {
		// Claude Code on macOS keeps the login in the Keychain.
		switch kb, kerr := f.keychain(ctx, keychain.ClaudeService(envValue(t.Env, t.EnvVar))); {
		case errors.Is(kerr, keychain.ErrNotFound):
		case kerr != nil:
			err = kerr
		case len(kb) > maxCredentials:
			err = fmt.Errorf("the Keychain item is larger than %d bytes", maxCredentials)
		default:
			b, err = kb, nil
		}
	}
	if loggedOut(err) {
		a.State, a.Note = StateLoggedOut, "not logged in — cairn account login "+t.Tool+" "+t.Name
		return
	}
	if err != nil {
		a.State, a.Note = StateError, err.Error()
		return
	}
	var c claudeCreds
	if json.Unmarshal(b, &c) != nil || c.OAuth.AccessToken == "" {
		a.State, a.Note = StateExpired, loginNote(t)
		return
	}
	a.secrets = append(a.secrets, c.OAuth.AccessToken)
	a.Plan = c.OAuth.SubscriptionType
	if exp := epoch(c.OAuth.ExpiresAt); !exp.IsZero() && exp.Before(f.now()) {
		// Not a refused login: the tool renews its token when it runs.
		a.State, a.Note = StateIdle, "token renews when "+t.Tool+" next runs on "+t.Name
		return
	}
	endpoint := f.ClaudeURL
	if endpoint == "" {
		endpoint = ClaudeURL
	}
	if u, err := url.Parse(endpoint); err != nil || u.Scheme != "https" {
		a.State, a.Note = StateError, "the usage endpoint must be https"
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		a.State, a.Note = StateError, "cannot build the request"
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.OAuth.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "cairn")
	req.Header.Set("Accept", "application/json")
	resp, err := f.client().Do(req)
	if err != nil {
		a.State, a.Note = StateError, netNote(ctx, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		a.State, a.Note = StateExpired, loginNote(t)
		return
	case resp.StatusCode != http.StatusOK:
		a.State, a.Note = StateError, fmt.Sprintf("the usage endpoint answered %d", resp.StatusCode)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		a.State, a.Note = StateError, netNote(ctx, err)
		return
	}
	ws, ok := claudeWindows(body)
	if !ok {
		a.State, a.Note = StateError, "the usage endpoint answered nothing cairn can read"
		return
	}
	a.State, a.Windows = StateOK, ws
}

// envValue is the value of variable name in env ("" when unset).
func envValue(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok && name != "" {
			return v
		}
	}
	return ""
}

// netNote is a network failure in a line (a timeout says so; the error of
// net/http names the URL, never a header).
func netNote(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "no answer in time"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return "cannot reach the usage endpoint: " + err.Error()
}

// claudeEmail is the account's address from its .claude.json (main: the
// one in the home directory); "" when unknown.
func claudeEmail(t Target) string {
	p := filepath.Join(t.Dir, ".claude.json")
	if t.Name == "main" {
		p = filepath.Join(t.Home, ".claude.json")
	}
	b, err := ReadPrivate(p, maxMeta, false)
	if err != nil {
		return ""
	}
	var m struct {
		OAuthAccount struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.OAuthAccount.EmailAddress
}

// claudeWindows reads the endpoint's answer: a "limits" list, else the
// older five_hour / seven_day / seven_day_<model> objects.
func claudeWindows(body []byte) ([]Window, bool) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return nil, false
	}
	ws := []Window{}
	var limits []struct {
		Kind     string   `json:"kind"`
		Percent  *float64 `json:"percent"`
		ResetsAt any      `json:"resets_at"`
		Scope    struct {
			Model struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	}
	if l, ok := raw["limits"]; ok && json.Unmarshal(l, &limits) == nil {
		for _, x := range limits {
			if x.Percent == nil {
				continue
			}
			label := x.Kind
			switch {
			case x.Kind == "session":
				label = "5h"
			case x.Kind == "weekly_all":
				label = "7d"
			case x.Scope.Model.DisplayName != "" && strings.HasPrefix(x.Kind, "weekly"):
				label = "7d " + x.Scope.Model.DisplayName
			case x.Scope.Model.DisplayName != "":
				label = x.Scope.Model.DisplayName
			}
			ws = append(ws, Window{Label: label, Percent: *x.Percent, ResetsAt: parseTime(x.ResetsAt)})
		}
		if len(ws) > 0 {
			return ws, true
		}
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		if k == "five_hour" || k == "seven_day" || strings.HasPrefix(k, "seven_day_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	found := false
	for _, k := range keys {
		var w *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    any      `json:"resets_at"`
		}
		if json.Unmarshal(raw[k], &w) != nil || w == nil {
			continue
		}
		found = true
		if w.Utilization == nil {
			continue
		}
		label := map[string]string{"five_hour": "5h", "seven_day": "7d"}[k]
		if label == "" {
			label = "7d " + strings.ReplaceAll(strings.TrimPrefix(k, "seven_day_"), "_", " ")
		}
		ws = append(ws, Window{Label: label, Percent: *w.Utilization, ResetsAt: parseTime(w.ResetsAt)})
	}
	return ws, found || len(ws) > 0
}

// parseTime reads an RFC 3339 string or Unix seconds/milliseconds.
func parseTime(v any) time.Time {
	switch x := v.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t.UTC()
		}
	case float64:
		return epoch(x)
	}
	return time.Time{}
}

// epoch is Unix seconds, or milliseconds when that large.
func epoch(x float64) time.Time {
	if x <= 0 {
		return time.Time{}
	}
	if x > 1e11 {
		return time.UnixMilli(int64(x)).UTC()
	}
	return time.Unix(int64(x), 0).UTC()
}
