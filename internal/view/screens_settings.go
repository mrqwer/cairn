package view

import (
	"context"

	"github.com/mrqwer/cairn/v4/internal/ui"
)

// settingsScreen is config explain: one row per key with its effective
// value, the default|changed tag, the file that set it and the
// prototype's hint below. Read-only until U5.
func settingsScreen(ctx context.Context, src Source, _ Params) (Screen, error) {
	s := Screen{ID: ScreenSettings, Title: ScreenSettings.Title(), Subtitle: SettingsSubtitle,
		Columns: []string{"KEY", "VALUE", "LAYER", "FILE"}, LoadedAt: src.Now()}
	ss, err := src.Settings(ctx)
	if err != nil {
		return failed(s, err, FixSettings)
	}
	for _, st := range ss {
		tag := State{TagDefault, ToneIdle}
		if st.Changed {
			tag = State{TagChanged, ToneInfo}
		}
		key := ui.SafeLine(st.Key)
		s.Rows = append(s.Rows, Row{ID: key, Cells: []string{key, Safe(st.Value), tag.Word, ui.SafeLine(st.File)},
			Pills: []Pill{{Label: tag.Word, State: tag}}, Sub: Hint(st.Key)})
	}
	if len(s.Rows) == 0 {
		s.Empty = SettingsEmpty
	}
	return s, nil
}
