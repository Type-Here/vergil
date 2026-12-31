package model

import (
	"slices"
	"strings"
	"testing"
)

func TestCheckTags(t *testing.T) {
	for _, c := range []struct {
		tags  []string
		check string
		want  []string
		err   string
	}{
		{nil, "", nil, ""},
		{[]string{" Security ", "security", "edge-case"}, "x", []string{"security", "edge-case"}, ""},
		{[]string{"perf"}, "x", nil, "unknown tag"},
		{[]string{"security"}, "", nil, "check is required"},
		{nil, "x", nil, "check needs a tag"},
		{[]string{"security", "edge-case", "tradeoff"}, "x", nil, "at most 2"},
	} {
		got, err := CheckTags(c.tags, c.check)
		if c.err == "" && (err != nil || !slices.Equal(got, c.want)) || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%v %q: %v %v", c.tags, c.check, got, err)
		}
	}
}

func TestPriority(t *testing.T) {
	for name, c := range map[string]struct {
		a     Annotation
		lines int
		want  Priority
	}{
		"plain":              {Annotation{Kind: KindAdded}, 5, PriorityNormal},
		"tagged":             {Annotation{Kind: KindAdded, Tags: []string{TagSecurity}}, 1, PriorityHigh},
		"removed":            {Annotation{Kind: KindRemoved}, 0, PriorityHigh},
		"large":              {Annotation{Kind: KindModified}, LargeBlock, PriorityHigh},
		"long comment":       {Annotation{Kind: KindAdded, Skipped: SkippedTrivial}, 90, PriorityLow},
		"obvious":            {Annotation{Kind: KindModified, Skipped: SkippedAgent}, 2, PriorityLow},
		"large, not judged":  {Annotation{Kind: KindAdded, Skipped: SkippedAgent}, 90, PriorityHigh},
		"explanations off":   {Annotation{Kind: KindAdded, Skipped: SkippedOff}, 3, PriorityNormal},
		"reminder not heard": {Annotation{Kind: KindAdded, Skipped: SkippedIgnored}, 3, PriorityNormal},
	} {
		if got := PriorityOf(c.a, c.lines); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
	old := Annotation{Kind: KindAdded, Anchor: Anchor{Range: Range{StartLine: 1, EndLine: 60}}}
	if old.WithPriority().Priority != PriorityHigh {
		t.Error("old annotation not ranked")
	}
}
