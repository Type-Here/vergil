// Package model defines the data exchanged between Claude Code, the vergil
// backend and the IDE frontends. These structs are the single source of truth:
// the JSON Schema and the TypeScript/Kotlin types are derived from them.
package model

import "time"

// Range is an inclusive, 1-based line range.
type Range struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine"`
}

// Overlaps reports whether two ranges share at least one line.
func (r Range) Overlaps(o Range) bool {
	return r.StartLine <= o.EndLine && o.StartLine <= r.EndLine
}

// Anchor ties an explanation to a piece of code in a way that survives edits.
type Anchor struct {
	File        string `json:"file"` // relative to the project root, forward slashes
	Symbol      string `json:"symbol,omitempty"`
	Range       Range  `json:"range"`
	ContentHash string `json:"contentHash,omitempty"` // "sha256:<hex>" of the normalized range text
	Snippet     string `json:"snippet,omitempty"`     // first lines of the range, for fuzzy re-anchoring
}

type Kind string

const (
	KindAdded    Kind = "added"
	KindModified Kind = "modified"
	KindRemoved  Kind = "removed"
)

func (k Kind) Valid() bool {
	return k == KindAdded || k == KindModified || k == KindRemoved
}

type Status string

const (
	StatusPending  Status = "pending"
	StatusRead     Status = "read"
	StatusApproved Status = "approved"
)

func (s Status) Valid() bool {
	return s == StatusPending || s == StatusRead || s == StatusApproved
}

// Related points to another symbol connected to the annotated code.
type Related struct {
	Symbol   string `json:"symbol"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Relation string `json:"relation"` // e.g. "calls", "uses", "called-by"
}

// LineNote explains a sub-range of an annotation (generated on demand).
type LineNote struct {
	Lines [2]int `json:"lines"`
	Text  string `json:"text"`
}

// Quiz is an optional comprehension check.
type Quiz struct {
	Question    string   `json:"question"`
	Choices     []string `json:"choices,omitempty"`
	Answer      string   `json:"answer"`
	Explanation string   `json:"explanation,omitempty"`
}

// Annotation is an explanation of one changed block, written by Claude
// through the annotate MCP tool.
type Annotation struct {
	ID         string     `json:"id"`
	CreatedAt  time.Time  `json:"createdAt"`
	SessionID  string     `json:"sessionId,omitempty"`
	EditID     string     `json:"editId,omitempty"`
	Anchor     Anchor     `json:"anchor"`
	Kind       Kind       `json:"kind"`
	Summary    string     `json:"summary"`
	Why        string     `json:"why,omitempty"`
	Related    []Related  `json:"related,omitempty"`
	LineByLine []LineNote `json:"lineByLine"`
	Quiz       *Quiz      `json:"quiz"`
	Status     Status     `json:"status"`
}

// Edit records what a file-editing tool actually changed, as reported by
// the PostToolUse hook.
type Edit struct {
	ID         string    `json:"id"`
	Timestamp  time.Time `json:"timestamp"`
	SessionID  string    `json:"sessionId"`
	Tool       string    `json:"tool"`
	File       string    `json:"file"`
	Ranges     []Range   `json:"ranges"` // changed lines in the file after the edit
	BeforeHash string    `json:"beforeHash,omitempty"`
	AfterHash  string    `json:"afterHash,omitempty"`
}
