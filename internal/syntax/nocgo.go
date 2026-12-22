//go:build !cgo

package syntax

const enabled = false

// Parse always fails without cgo: tree-sitter is a C library.
func Parse(path, text string) (Outline, bool) {
	return Outline{}, false
}

// Trivia always fails without cgo.
func Trivia(path, text string) (map[int]bool, bool) {
	return nil, false
}
