package weighted

import "testing"

func TestPickIndexDistribution(t *testing.T) {
	state := map[int64]int{}
	live := map[int64]bool{1: true, 2: true}
	counts := map[int64]int{}
	for range 300 {
		idx := PickIndex([]int64{1, 2}, []int{10, 20}, live, state, nil)
		if idx < 0 {
			t.Fatal("no pick")
		}
		counts[[]int64{1, 2}[idx]]++
	}
	if counts[1] != 100 || counts[2] != 200 {
		t.Fatalf("counts = %v, want 100/200", counts)
	}
}

func TestPickIndexNonPositiveWeightCountsAsOne(t *testing.T) {
	state := map[int64]int{}
	live := map[int64]bool{1: true, 2: true}
	counts := map[int64]int{}
	for range 100 {
		counts[[]int64{1, 2}[PickIndex([]int64{1, 2}, []int{0, -5}, live, state, nil)]]++
	}
	if counts[1] != 50 || counts[2] != 50 {
		t.Fatalf("counts = %v, want 50/50", counts)
	}
}

func TestPickIndexPrunesStateNotLive(t *testing.T) {
	state := map[int64]int{1: 5, 2: 7, 3: 9}
	PickIndex([]int64{1, 3}, []int{1, 1}, map[int64]bool{1: true, 3: true}, state, nil)
	if _, ok := state[2]; ok {
		t.Fatalf("state still retains pruned id 2: %v", state)
	}
}

func TestPickIndexSkip(t *testing.T) {
	state := map[int64]int{}
	live := map[int64]bool{1: true, 2: true}
	skip := func(id int64) bool { return id == 2 }
	if idx := PickIndex([]int64{1, 2}, []int{1, 100}, live, state, skip); idx != 0 {
		t.Fatalf("idx = %d, want 0 (id 2 skipped)", idx)
	}
	if state[2] != 100 {
		t.Fatalf("skipped id state = %d, want 100 (cooling keeps weight state)", state[2])
	}
	// All skipped -> -1, no state change.
	if idx := PickIndex([]int64{1}, []int{1}, live, state, func(int64) bool { return true }); idx != -1 {
		t.Fatalf("idx = %d, want -1", idx)
	}
}
