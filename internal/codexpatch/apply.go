package codexpatch

// Apply returns the lines of a file after an Update, for a hook that runs
// before Codex applies the patch. ok is false when a hunk is not found.
func Apply(f File, lines []string) (out []string, ok bool) {
	pos, copied := 0, 0
	for _, c := range f.Chunks {
		for _, a := range c.Anchors {
			pos = seek(lines, a, pos)
		}
		before, after, _, _ := sides(c)
		start := pos
		if len(before) > 0 {
			if start = find(lines, before, pos, c.EOF); start < 0 {
				return nil, false
			}
		} else if len(c.Anchors) == 0 { // only additions, nowhere in particular
			start = len(lines)
		}
		out = append(out, lines[copied:start]...)
		out = append(out, after...)
		pos = start + len(before)
		copied = pos
	}
	return append(out, lines[copied:]...), true
}
