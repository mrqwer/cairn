package tui

// SetFirstFrameHook sets the hook called right after the first frame;
// the returned func puts the old one back.
func SetFirstFrameHook(f func()) (restore func()) {
	old := firstFrameHook
	firstFrameHook = f
	return func() { firstFrameHook = old }
}
