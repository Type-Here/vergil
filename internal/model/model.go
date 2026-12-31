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
	StatusChanges  Status = "changes" // the user asked for a correction (step mode)
)

func (s Status) Valid() bool {
	return s == StatusPending || s == StatusRead || s == StatusApproved || s == StatusChanges
}

// Reasons an annotation has no why: Vergil recorded the change itself.
const (
	SkippedTrivial = "trivial" // imports, comments, whitespace: never asked
	SkippedAgent   = "agent"   // the agent judged it not worth explaining
	SkippedOff     = "off"     // explanations are turned off
	SkippedIgnored = "ignored" // the agent did not explain it when reminded
)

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

// Quiz is an optional comprehension check on a block, written on demand by
// the detail model: one multiple-choice question about its behaviour.
type Quiz struct {
	Question    string    `json:"question"`
	Choices     []string  `json:"choices"`
	Answer      int       `json:"answer"` // index of the right choice
	Explanation string    `json:"explanation"`
	Lines       [2]int    `json:"lines,omitempty"`  // the lines that hold the answer, relative to the block
	Chosen      *int      `json:"chosen,omitempty"` // the user's choice, once answered
	Model       string    `json:"model"`
	At          time.Time `json:"at"`
	ContentHash string    `json:"contentHash"` // block the question is about; differs from the code's => stale
}

// Annotation is an explanation of one changed block. Claude writes only the
// symbol and the why through the annotate MCP tool; the backend computes the
// anchor, the kind and the edits it covers.
type Annotation struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	SessionID string    `json:"sessionId,omitempty"`
	PromptID  string    `json:"promptId,omitempty"` // user request the explained change belongs to
	EditID    string    `json:"editId,omitempty"`   // newest edit explained (kept for older readers)
	EditIDs   []string  `json:"editIds,omitempty"`  // every recorded edit this explanation covers
	Anchor    Anchor    `json:"anchor"`
	Kind      Kind      `json:"kind"`
	Summary   string    `json:"summary,omitempty"` // generated on demand by the detail model
	Why       string    `json:"why,omitempty"`
	// Tags (Tag*) say what to check in the block, Check is the sentence that
	// explains it; both are set or neither.
	Tags     []string `json:"tags,omitempty"`
	Check    string   `json:"check,omitempty"`
	Priority Priority `json:"priority,omitempty"` // computed when saved
	// Skipped tells why Why is empty: Vergil recorded the change itself
	// (SkippedTrivial, SkippedAgent, SkippedOff, SkippedIgnored).
	Skipped    string      `json:"skipped,omitempty"`
	Related    []Related   `json:"related,omitempty"`
	Language   string      `json:"language,omitempty"` // language the why was requested in
	LineByLine []LineNote  `json:"lineByLine"`
	Detail     *DetailInfo `json:"detail,omitempty"`
	QA         []QA        `json:"qa,omitempty"`      // questions asked in the line-by-line mode
	Quizzes    []Quiz      `json:"quizzes,omitempty"` // oldest first
	Status     Status      `json:"status"`
	ApprovedAt time.Time   `json:"approvedAt,omitzero"`  // with StatusApproved
	ApprovedBy string      `json:"approvedBy,omitempty"` // git's user.name
	// Feedback is the correction the user asked for, with StatusChanges;
	// FeedbackSent: the agent has received it.
	Feedback     string `json:"feedback,omitempty"`
	FeedbackSent bool   `json:"feedbackSent,omitempty"`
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

// TraceNext is an edge of a trace: the step that follows, and when.
type TraceNext struct {
	To        string `json:"to"`
	Condition string `json:"condition,omitempty"` // set on branches: "if the coupon is valid"
}

// BranchMark labels a line of a step where a branch is taken
// ("branch: expired"). Line is relative to the step's range.
type BranchMark struct {
	Line    int    `json:"line"`
	Snippet string `json:"snippet"` // the line's text, to find it again
	Label   string `json:"label"`
}

// TraceStep is one stop of a guided flow.
type TraceStep struct {
	ID       string       `json:"id"`
	Anchor   Anchor       `json:"anchor"`
	Text     string       `json:"text"`
	Next     []TraceNext  `json:"next,omitempty"`
	Marks    []BranchMark `json:"marks,omitempty"`
	Verified bool         `json:"verified"` // the symbol was found in the file
}

// Trace is a guided flow through the code: a graph of steps, not a list,
// because branches are where a reader gets lost.
type Trace struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Query     string      `json:"query,omitempty"` // what the user asked for
	CreatedAt time.Time   `json:"createdAt"`
	SessionID string      `json:"sessionId,omitempty"`
	Source    string      `json:"source"`             // "agent" or "codetour"
	TourFile  string      `json:"tourFile,omitempty"` // the .tour file it was imported from
	Entry     string      `json:"entry"`
	Steps     []TraceStep `json:"steps"`
}

// Step returns the step with the given id.
func (t Trace) Step(id string) (TraceStep, bool) {
	for _, s := range t.Steps {
		if s.ID == id {
			return s, true
		}
	}
	return TraceStep{}, false
}
