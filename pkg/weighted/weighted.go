// Package weighted holds the single smooth weighted round-robin picker
// shared by the proxy failover (cooling connections) and the registry
// probe. Callers own the state map and its mutex; this package only mutates
// the state the caller passes in.
package weighted

// PickIndex selects one index into ids/weights by smooth weighted
// round-robin: every eligible entry's state grows by its effective weight,
// the largest wins, then its state drops by the total. Weights <= 0 count
// as 1. State entries for ids not in live are pruned before picking.
//
// skip marks entries as ineligible for selection (proxy: connections in
// cooldown); pass nil to consider every entry. Skipped entries still
// accumulate weight (their rotation state is preserved), they only cannot
// win. Returns -1 when no entry is eligible.
func PickIndex(ids []int64, weights []int, live map[int64]bool, state map[int64]int, skip func(id int64) bool) int {
	for id := range state {
		if !live[id] {
			delete(state, id)
		}
	}
	bestIdx, best := -1, 0
	total := 0
	for i, id := range ids {
		w := weights[i]
		if w <= 0 {
			w = 1
		}
		state[id] += w
		total += w
		if skip != nil && skip(id) {
			continue // cooling: keep weight state, cannot win this round
		}
		if bestIdx == -1 || state[id] > best {
			bestIdx, best = i, state[id]
		}
	}
	if bestIdx >= 0 {
		state[ids[bestIdx]] -= total
	}
	return bestIdx
}
