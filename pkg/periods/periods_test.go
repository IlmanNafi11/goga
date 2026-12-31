package periods

import (
	"testing"
	"time"
)

func TestPeriods(t *testing.T) {
	if len(All) != 9 {
		t.Fatalf("len(All) = %d, want 9", len(All))
	}
	want := map[string]time.Duration{
		"1m": time.Minute, "5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute,
		"1h": time.Hour, "6h": 6 * time.Hour, "1d": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour,
	}
	for code, d := range want {
		if got := Duration(code); got != d {
			t.Errorf("Duration(%q) = %v, want %v", code, got, d)
		}
	}
	if Duration("2m") != 0 || Duration("") != 0 {
		t.Error("unknown code has a non-zero duration")
	}
	if All[0].Code != "1m" || All[8].Code != "30d" {
		t.Fatalf("All order = %v", All)
	}
}
