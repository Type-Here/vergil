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

// LineNote explains some lines of an annotated block (generated on demand).
// Lines are relative to the block: [1, 1] is its first line, so notes stay
// valid when the block moves.
type LineNote struct {
	Lines [2]int `json:"lines"`
	Text  string `json:"text"`
}

// QA is a question the user asked about some lines of a block, with the
// detail model's answer. Lines are relative to the block, like LineNote.
type QA struct {
	Lines    [2]int    `json:"lines"`
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
	Model    string    `json:"model"`
	At       time.Time `json:"at"`
}

// DetailInfo records how the on-demand detail was generated.
type DetailInfo struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Model       string    `json:"model"`       // e.g. "claude:haiku"
	ContentHash string    `json:"contentHash"` // block the detail explains; differs from the code's => stale
}

// Quiz is an optional comprehension check.
type Quiz struct {
	Question    string   `json:"question"`
	Choices     []string `json:"choices,omitempty"`
	Answer      string   `json:"answer"`
	Explanation string   `json:"explanation,omitempty"`
}

// Annotation is an explanation of one changed block. Claude writes only the
// symbol and the why through the annotate MCP tool; the backend computes the
// anchor, the kind and the edits it covers.
type Annotation struct {
	ID         string      `json:"id"`
	CreatedAt  time.Time   `json:"createdAt"`
	SessionID  string      `json:"sessionId,omitempty"`
	PromptID   string      `json:"promptId,omitempty"` // user request the explained change belongs to
	EditID     string      `json:"editId,omitempty"`   // newest edit explained (kept for older readers)
	EditIDs    []string    `json:"editIds,omitempty"`  // every recorded edit this explanation covers
	Anchor     Anchor      `json:"anchor"`
	Kind       Kind        `json:"kind"`
	Summary    string      `json:"summary,omitempty"` // generated on demand by the detail model
	Why        string      `json:"why,omitempty"`
	Related    []Related   `json:"related,omitempty"`
	Language   string      `json:"language,omitempty"` // language the why was requested in
	LineByLine []LineNote  `json:"lineByLine"`
	Detail     *DetailInfo `json:"detail,omitempty"`
	QA         []QA        `json:"qa,omitempty"` // questions asked in the line-by-line mode
	Quiz       *Quiz       `json:"quiz"`
	Status     Status      `json:"status"`
}

// Hunk is one block of a unified diff, as in Claude Code's structuredPatch.
// Each line starts with " " (context), "+" (added) or "-" (removed).
type Hunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// Edit records what a file-editing tool actually changed, as reported by
// the PostToolUse hook.
type Edit struct {
	ID         string    `json:"id"`
	Timestamp  time.Time `json:"timestamp"`
	SessionID  string    `json:"sessionId"`
	PromptID   string    `json:"promptId,omitempty"` // user turn the edit belongs to
	Tool       string    `json:"tool"`
	File       string    `json:"file"`
	Ranges     []Range   `json:"ranges"` // changed lines in the file after the edit
	Patch      []Hunk    `json:"patch,omitempty"`
	BeforeHash string    `json:"beforeHash,omitempty"`
	AfterHash  string    `json:"afterHash,omitempty"`
}

// Prompt is a user request to the agent, recorded by the UserPromptSubmit
// hook so the IDE can title a group of changes with what was asked.
type Prompt struct {
	ID        string    `json:"id"` // Claude Code's prompt_id
	SessionID string    `json:"sessionId"`
	Text      string    `json:"text"` // trimmed, at most PromptTextMax runes
	Timestamp time.Time `json:"timestamp"`
}

// PromptTextMax caps the stored request text.
const PromptTextMax = 500
