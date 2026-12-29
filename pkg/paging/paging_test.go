package paging

import "testing"

func TestNormalize(t *testing.T) {
	if p, s, err := Normalize(1, 10, 100); err != nil || p != 1 || s != 10 {
		t.Fatalf("Normalize(1,10,100) = %d,%d,%v", p, s, err)
	}
	if _, _, err := Normalize(0, 10, 100); err == nil {
		t.Fatal("page 0 accepted")
	}
	if _, _, err := Normalize(1, 0, 100); err == nil {
		t.Fatal("pageSize 0 accepted")
	}
	if _, _, err := Normalize(1, 101, 100); err == nil {
		t.Fatal("pageSize 101 accepted")
	}
	if Offset(3, 25) != 50 {
		t.Fatalf("Offset(3,25) = %d, want 50", Offset(3, 25))
	}
}
