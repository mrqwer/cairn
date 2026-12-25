//go:build unix && !linux && !darwin

package host

func procStart(int) string { return "" }
