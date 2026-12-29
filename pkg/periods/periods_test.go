package periods

import "testing"

func TestPeriods(t *testing.T) {
	if len(All) != 9 {
		t.Fatalf("len(All) = %d, want 9", len(All))
	}
	for _, code := range []string{"1m", "5m", "15m", "30m", "1h", "6h", "1d", "7d", "30d"} {
		if !Valid(code) {
			t.Errorf("Valid(%q) = false", code)
		}
	}
	if Valid("2m") || Valid("") {
		t.Error("invalid code accepted")
	}
	if SQLList() != "('1m','5m','15m','30m','1h','6h','1d','7d','30d')" {
		t.Fatalf("SQLList = %s", SQLList())
	}
	if len(Codes()) != 9 || Codes()[0] != "1m" || Codes()[8] != "30d" {
		t.Fatalf("Codes = %v", Codes())
	}
}
