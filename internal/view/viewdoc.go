package view

import "github.com/mrqwer/cairn/v4/internal/viewdoc"

// The documents cairn-desk shares with cairn web live in viewdoc (no tmux,
// no workspace: they build for Windows); the views name them here.
type (
	Tone        = viewdoc.Tone
	ConvCtx     = viewdoc.ConvCtx
	ChatMsg     = viewdoc.ChatMsg
	ChatJSON    = viewdoc.ChatJSON
	BoardView   = viewdoc.BoardView
	ChangesJSON = viewdoc.ChangesJSON
	ChangedTree = viewdoc.ChangedTree
	ChangedFile = viewdoc.ChangedFile
)

// Tones, bounds and thresholds (viewdoc's).
const (
	ToneOK   = viewdoc.ToneOK
	ToneWarn = viewdoc.ToneWarn
	ToneCrit = viewdoc.ToneCrit
	ToneInfo = viewdoc.ToneInfo
	ToneIdle = viewdoc.ToneIdle

	MaxChatMsgs     = viewdoc.MaxChatMsgs
	DefaultChatMsgs = viewdoc.DefaultChatMsgs

	BoardNext     = viewdoc.BoardNext
	BoardLastDone = viewdoc.BoardLastDone
	BoardNotesMax = viewdoc.BoardNotesMax

	CtxWarn   = viewdoc.CtxWarn
	CtxCrit   = viewdoc.CtxCrit
	CtxNotify = viewdoc.CtxNotify

	ChangesMaxFiles    = viewdoc.ChangesMaxFiles
	ChangesMaxDiff     = viewdoc.ChangesMaxDiff
	ChangesMaxFileDiff = viewdoc.ChangesMaxFileDiff
	ChangesGitTimeout  = viewdoc.ChangesGitTimeout
	ChangesDeadline    = viewdoc.ChangesDeadline
	ChangesMaxTrees    = viewdoc.ChangesMaxTrees
)

// Functions of viewdoc the views and cairn web call.
var (
	ChatPage  = viewdoc.ChatPage
	BoardOf   = viewdoc.BoardOf
	ChangesIn = viewdoc.ChangesIn
	ConvGlyph = viewdoc.ConvGlyph
	CtxLine   = viewdoc.CtxLine
)
