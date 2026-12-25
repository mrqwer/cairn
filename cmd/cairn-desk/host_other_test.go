//go:build !linux && !darwin

package main

// The hosted-session test runs on Linux and macOS.
func echoTool() {}
