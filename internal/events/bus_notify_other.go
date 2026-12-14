//go:build !linux

package events

import "context"

// notify is nil off Linux: Watch polls seq.
func notify(context.Context, string) <-chan struct{} { return nil }
