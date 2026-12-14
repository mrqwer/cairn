package view

import (
	"path/filepath"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
)

// ConvTitles is the title and last activity of each conversation of cs
// whose transcript is found, cached under the cache dir (see index.Titles).
func ConvTitles(e Env, cs []conv.Conversation) map[string]index.TitleInfo {
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return map[string]index.TitleInfo{}
	}
	t := index.Titles{File: filepath.Join(e.Dirs.Cache, "agents", "titles.json"), Root: e.Root, Home: e.Dirs.Home}
	return t.Lookup(as, cs)
}
