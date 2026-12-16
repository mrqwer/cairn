package config_test

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
)

func TestSizeParseAndJournald(t *testing.T) {
	tests := []struct {
		in      string
		bytes   int64
		journal string
		wantErr bool
	}{
		{"1G", 1073741824, "1G", false},
		{"500M", 500 << 20, "500M", false},
		{"20MB", 20971520, "20M", false},
		{"2GiB", 2 << 30, "2G", false},
		{"512K", 512 << 10, "512K", false},
		{"4096", 4096, "4K", false},
		{"1000", 1000, "1000", false},
		{"1T", 1 << 40, "1T", false},
		{"1536M", 1536 << 20, "1536M", false},
		{"0", 0, "0", false},
		{"1.5G", 0, "", true},
		{"-1G", 0, "", true},
		{"", 0, "", true},
		{"G", 0, "", true},
		{"1X", 0, "", true},
		{"99999999999T", 0, "", true},
	}
	for _, tc := range tests {
		got, err := config.ParseSize(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: want error, got %+v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got.Bytes != tc.bytes {
			t.Errorf("%q: bytes = %d, want %d", tc.in, got.Bytes, tc.bytes)
		}
		if j := got.Journald(); j != tc.journal {
			t.Errorf("%q: Journald = %q, want %q", tc.in, j, tc.journal)
		}
		txt, _ := got.MarshalText()
		var back config.Size
		if err := back.UnmarshalText(txt); err != nil || back != got {
			t.Errorf("%q: text round trip %q -> %+v, %v", tc.in, txt, back, err)
		}
	}
}

func TestPercentParse(t *testing.T) {
	for in, want := range map[string]int{"85%": 85, "0%": 0, "100%": 100} {
		got, err := config.ParsePercent(in)
		if err != nil || got.Value != want {
			t.Errorf("%q: %+v, %v", in, got, err)
		}
		txt, _ := got.MarshalText()
		if string(txt) != in {
			t.Errorf("%q marshals to %q", in, txt)
		}
	}
	for _, in := range []string{"101%", "85", "", "%", "-1%", "8.5%", "85 %x"} {
		if got, err := config.ParsePercent(in); err == nil {
			t.Errorf("%q accepted: %+v", in, got)
		}
	}
}
