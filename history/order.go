package history

import "slices"

// precedes returns the trusted happened-before relation between records.
// Without a shared recorder, only call-to-reply and declared edges count.
func (f *File) precedes() func(a, b Row) bool {
	if f.Envelope.Ordering.Source == OrderRecorder {
		return func(a, b Row) bool { return a.Ord < b.Ord }
	}
	place := make(map[string]int, len(f.Rows))
	for i, r := range f.Rows {
		place[r.ID] = i
	}
	next := make([][]int, len(f.Rows))
	for id, after := range f.successors() {
		for _, x := range after {
			next[place[id]] = append(next[place[id]], place[x])
		}
	}
	reach := make([][]bool, len(f.Rows)) // 25 MB at the row limit
	return func(a, b Row) bool {
		from := place[a.ID]
		if reach[from] == nil {
			seen, todo := make([]bool, len(f.Rows)), slices.Clone(next[from])
			for len(todo) > 0 {
				i := todo[len(todo)-1]
				todo = todo[:len(todo)-1]
				if !seen[i] {
					seen[i] = true
					todo = append(todo, next[i]...)
				}
			}
			reach[from] = seen
		}
		return reach[from][place[b.ID]]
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
