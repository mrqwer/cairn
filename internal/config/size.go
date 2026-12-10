package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Size is a byte count written in config as "1G", "500M", "20MB", "2GiB",
// "512K" or a bare number of bytes. Multiples are binary (K = 1024), as in
// journald.
type Size struct{ Bytes int64 }

var sizeRe = regexp.MustCompile(`^(\d+)\s*([KMGT]?)(?:I?B)?$`)

var sizeShift = map[string]uint{"": 0, "K": 10, "M": 20, "G": 30, "T": 40}

// ParseSize parses a size such as "1G" or "20MB".
func ParseSize(s string) (Size, error) {
	m := sizeRe.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil {
		return Size{}, fmt.Errorf("invalid size %q: want a whole number with an optional K, M, G or T such as 1G or 20MB", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	shift := sizeShift[m[2]]
	if err != nil || n > math.MaxInt64>>shift {
		return Size{}, fmt.Errorf("invalid size %q: value too large", s)
	}
	return Size{n << shift}, nil
}

// Journald renders s in the shortest exact journald/systemd spelling: the
// largest of K, M, G, T that divides it, or plain bytes.
func (s Size) Journald() string {
	if s.Bytes <= 0 {
		return strconv.FormatInt(max(s.Bytes, 0), 10)
	}
	for _, u := range []struct {
		name  string
		shift uint
	}{{"T", 40}, {"G", 30}, {"M", 20}, {"K", 10}} {
		if s.Bytes%(1<<u.shift) == 0 {
			return strconv.FormatInt(s.Bytes>>u.shift, 10) + u.name
		}
	}
	return strconv.FormatInt(s.Bytes, 10)
}

// String is the Journald spelling.
func (s Size) String() string { return s.Journald() }

// MarshalText implements encoding.TextMarshaler.
func (s Size) MarshalText() ([]byte, error) { return []byte(s.Journald()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Size) UnmarshalText(b []byte) error {
	v, err := ParseSize(string(b))
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// Percent is a whole percentage written in config as "85%" (0 to 100).
type Percent struct{ Value int }

var percentRe = regexp.MustCompile(`^(\d{1,3})%$`)

// ParsePercent parses "85%".
func ParsePercent(s string) (Percent, error) {
	m := percentRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Percent{}, fmt.Errorf("invalid percentage %q: want a whole number with %% such as 85%%", s)
	}
	n, _ := strconv.Atoi(m[1])
	if n > 100 {
		return Percent{}, fmt.Errorf("invalid percentage %q: above 100%%", s)
	}
	return Percent{n}, nil
}

// String renders "85%".
func (p Percent) String() string { return strconv.Itoa(p.Value) + "%" }

// MarshalText implements encoding.TextMarshaler.
func (p Percent) MarshalText() ([]byte, error) { return []byte(p.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (p *Percent) UnmarshalText(b []byte) error {
	v, err := ParsePercent(string(b))
	if err != nil {
		return err
	}
	*p = v
	return nil
}
