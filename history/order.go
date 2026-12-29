package history

// precedes returns the trusted happened-before relation between records.
// Without a shared recorder, only call-to-reply and declared edges count.
func (f *File) precedes() func(a, b Row) bool {
	if f.Envelope.Ordering.Source == OrderRecorder {
		return func(a, b Row) bool { return a.Ord < b.Ord }
	}
	next := f.successors()
	reach := map[string]map[string]bool{}
	return func(a, b Row) bool {
		if reach[a.ID] == nil {
			seen := map[string]bool{}
			todo := append([]string(nil), next[a.ID]...)
			for len(todo) > 0 {
				id := todo[len(todo)-1]
				todo = todo[:len(todo)-1]
				if !seen[id] {
					seen[id] = true
					todo = append(todo, next[id]...)
				}
			}
			reach[a.ID] = seen
		}
		return reach[a.ID][b.ID]
	}
}

func (f *File) successors() map[string][]string {
	next, call := map[string][]string{}, map[string]string{}
	for _, r := range f.Rows {
		if r.Type == "invoke" {
			call[r.Attempt] = r.ID
		}
	}
	for _, r := range f.Rows {
		if c := call[r.Attempt]; r.Type == "observe" && c != "" {
			next[c] = append(next[c], r.ID)
		}
	}
	if f.Envelope.Ordering.Source == OrderEdges {
		for _, e := range f.Edges {
			next[e.Before] = append(next[e.Before], e.After)
		}
	}
	return next
}

// cyclic peels records with no remaining predecessor. Any left over form a cycle.
func (f *File) cyclic() bool {
	next, in := f.successors(), map[string]int{}
	for _, r := range f.Rows {
		for _, b := range next[r.ID] {
			in[b]++
		}
	}
	var todo []string
	for _, r := range f.Rows {
		if in[r.ID] == 0 {
			todo = append(todo, r.ID)
		}
	}
	done := 0
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		done++
		for _, b := range next[id] {
			if in[b]--; in[b] == 0 {
				todo = append(todo, b)
			}
		}
	}
	return done < len(f.Rows)
}
