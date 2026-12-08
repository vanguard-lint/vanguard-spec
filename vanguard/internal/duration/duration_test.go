package duration

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"90d", 90 * 24 * time.Hour},
		{"24h", 24 * time.Hour},
		{"2w", 14 * 24 * time.Hour},
		{"1mo", 30 * 24 * time.Hour},
		{"1y", 365 * 24 * time.Hour},
		{"7", 7 * 24 * time.Hour}, // bare integer defaults to days
		{" 5m-invalid ", 0},
	}
	for _, tc := range tests {
		got, err := Parse(tc.in)
		if tc.in == " 5m-invalid " {
			if err == nil {
				t.Fatalf("minutes are not in the grammar: %q must fail", tc.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Parse(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("Parse(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestParseTunable(t *testing.T) {
	for _, s := range []string{"5m", "600s", "2m30s"} {
		if _, err := ParseTunable(s); err != nil {
			t.Fatalf("ParseTunable(%q): %v", s, err)
		}
	}
}

func TestRejections(t *testing.T) {
	for _, s := range []string{"", "1.5d", "1h30m", "30s", "-2d", "d", "1D", "mo"} {
		if _, err := Parse(s); err == nil {
			t.Fatalf("Parse(%q) must fail", s)
		}
	}
}

// Overflow: durations beyond time.Duration's int64 range (~292y) must fail
// loud, not wrap negative (which downstream reads as "clock disabled").
func TestParseOverflowFailsLoud(t *testing.T) {
	for _, s := range []string{"293y", "300y", "10000000d", "10000000000h",
		// 2^62 days: the old guard multiplied before comparing, and this
		// product wrapped to zero, sailing through as "clock disabled"
		// (bug sweep F1, reproduced before the guard compared by division).
		"4611686018427387904d", "9223372036854775807d"} {
		d, err := Parse(s)
		if err == nil {
			t.Fatalf("Parse(%q) must fail, got %v", s, d)
		}
		if d > 0 {
			t.Fatalf("Parse(%q) overflowed to %v", s, d)
		}
	}
	// The largest legal year and day counts still parse.
	if d, err := Parse("292y"); err != nil || d <= 0 {
		t.Fatalf("Parse(292y) must succeed: %v %v", d, err)
	}
	if d, err := Parse("106751d"); err != nil || d <= 0 {
		t.Fatalf("Parse(max legal days) must succeed: %v %v", d, err)
	}
	if _, err := Parse("106752d"); err == nil {
		t.Fatal("Parse(106752d) is one day past time.Duration and must fail")
	}
}
