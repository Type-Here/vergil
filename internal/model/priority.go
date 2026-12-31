package model

import (
	"fmt"
	"slices"
	"strings"
)

// Tags say what the user should check in a block. The set is fixed, so the
// IDEs can translate and colour them.
const (
	TagAssumption     = "assumption"      // takes something for granted that the code does not verify
	TagEdgeCase       = "edge-case"       // handles a boundary case, or leaves it out on purpose
	TagSecurity       = "security"        // authentication, permissions, input validation, secrets
	TagBehaviorChange = "behavior-change" // changes something callers or users rely on
	TagTradeoff       = "tradeoff"        // a choice with reasonable alternatives
	TagIncomplete     = "incomplete"      // a stub, a temporary solution, a known limit
)

// Tags lists every tag.
var Tags = []string{TagAssumption, TagEdgeCase, TagSecurity, TagBehaviorChange, TagTradeoff, TagIncomplete}

// MaxTags per block: with more, none of them stands out.
const MaxTags = 2

// CheckTags returns the tags cleaned up, or what is wrong with them. A tag
// needs a note that says what to check, and the note needs a tag.
func CheckTags(tags []string, check string) ([]string, error) {
	var out []string
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || slices.Contains(out, t) {
			continue
		}
		if !slices.Contains(Tags, t) {
			return nil, fmt.Errorf("unknown tag %q; use %s, or no tag", t, strings.Join(Tags, ", "))
		}
		out = append(out, t)
	}
	switch {
	case len(out) > MaxTags:
		return nil, fmt.Errorf("at most %d tags; keep the ones that matter most", MaxTags)
	case len(out) > 0 && check == "":
		return nil, fmt.Errorf("check is required with tags: one sentence on what the user should verify")
	case len(out) == 0 && check != "":
		return nil, fmt.Errorf("check needs a tag (%s)", strings.Join(Tags, ", "))
	}
	return out, nil
}

// Priority is how much a block deserves the user's attention.
type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
	PriorityLow    Priority = "low"
)

// LargeBlock is the number of changed lines from which a block is worth a
// closer look by its size alone.
const LargeBlock = 40

// PriorityOf ranks a block. Low is only for changes judged obvious: those
// left without a why for another reason (explanations off, reminder
// ignored) were judged by nobody.
func PriorityOf(a Annotation, changedLines int) Priority {
	switch {
	case len(a.Tags) > 0:
		return PriorityHigh
	case a.Skipped == SkippedTrivial:
		return PriorityLow
	case a.Kind == KindRemoved, changedLines >= LargeBlock:
		return PriorityHigh
	case a.Skipped == SkippedAgent:
		return PriorityLow
	}
	return PriorityNormal
}

// WithPriority fills in the priority of an annotation written before
// priorities existed. How many lines changed is known only for added blocks.
func (a Annotation) WithPriority() Annotation {
	if a.Priority == "" {
		n := 0
		if a.Kind == KindAdded {
			n = a.Anchor.Range.EndLine - a.Anchor.Range.StartLine + 1
		}
		a.Priority = PriorityOf(a, n)
	}
	return a
}
