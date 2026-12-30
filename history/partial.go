package history

// recorderOrders asks whether every possible interleaving of the rows has
// some legal linearization. The linearization can differ between interleavings.
// A mixed result or exhausted shared work budget proves neither verdict.
func recorderOrders(rows []Row, claims []*claim, ops []op, before func(Row, Row) bool, remaining int) Verdict {
	f := newFrontier(len(rows), func(i, j int) bool { return before(rows[i], rows[j]) })
	pos := map[string]int{}
	seen := map[uint64]Verdict{}
	var result Verdict
	var visit func() bool
	visit = func() bool {
		if len(pos) == len(rows) {
			// One request may have several attempts. Its interval starts at
			// the first call and ends at the first definitive observation.
			var start, end [8]int
			for i, c := range claims {
				start[i], end[i] = len(rows)+1, len(rows)+1
				for _, r := range c.calls {
					start[i] = min(start[i], pos[r.ID])
				}
				for _, r := range c.ends {
					end[i] = min(end[i], pos[r.ID])
				}
			}
			var key uint64
			for i := range ops {
				for j := range ops {
					if end[i] < start[j] {
						key |= 1 << uint(8*i+j)
					}
				}
			}
			v, ok := seen[key]
			if !ok {
				v, _ = enumerateWithin(ops, func(i, j int) bool { return end[i] < start[j] }, &remaining)
				seen[key] = v
			}
			if result == "" {
				result = v
			}
			return v != Inconclusive && result == v
		}
		for i, r := range rows {
			if pos[r.ID] != 0 || f.waits[i] != 0 {
				continue
			}
			remaining--
			if remaining < 0 {
				return false
			}
			pos[r.ID] = len(pos) + 1
			f.move(i, -1)
			if !visit() {
				return false
			}
			f.move(i, 1)
			delete(pos, r.ID)
		}
		return true
	}
	if !visit() || result == "" {
		return Inconclusive
	}
	return result
}
