//go:build !linux

package sleep

import (
	"errors"
	"fmt"
)

// Hibernation is linux-only: off linux the probes report that.
var errNotLinux = fmt.Errorf("hibernation probes: %w (linux only)", errors.ErrUnsupported)

// FirstPhysicalOffset is linux-only.
func FirstPhysicalOffset(string) (uint64, error) { return 0, errNotLinux }

// RdevOf is linux-only.
func RdevOf(string) (string, error) { return "", errNotLinux }

// FSType is linux-only.
func FSType(string) (int64, error) { return 0, errNotLinux }

// DeviceOf is linux-only.
func DeviceOf(string) (string, error) { return "", errNotLinux }
