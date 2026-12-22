// Package step implements the step mode: the agent stops after each change
// until the user approves its explanation, or asks for a correction, in the
// IDE.
//
// The hooks enforce it, not the model's good will, and the user's answer
// travels through the annotation files. It is active only while an IDE is
// open on the project: with nobody to answer, the agent would wait forever.
package step

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

const (
	stateFile = "step.json" // {"enabled":true}
	ideFile   = "ide.json"  // rewritten while the IDE is open: its age tells
	beatEvery = 5 * time.Second
	staleAge  = 20 * time.Second
)

type state struct {
	Enabled bool `json:"enabled"`
}

// Enabled reports whether the user turned the step mode on.
func Enabled(s *store.Store) bool {
	var st state
	return s.ReadState(stateFile, &st) == nil && st.Enabled
}

// Set turns the step mode on or off. Only the IDE calls it.
func Set(s *store.Store, on bool) error {
	if on {
		if err := beat(s); err != nil {
			return err
		}
	}
	return s.WriteState(stateFile, state{Enabled: on})
}

func beat(s *store.Store) error {
	return s.WriteState(ideFile, map[string]int{"pid": os.Getpid()})
}

// Beat tells the hooks that the IDE is open, until ctx ends. It writes
// nothing while the step mode is off.
func Beat(ctx context.Context, s *store.Store) {
	tick := time.NewTicker(beatEvery)
	defer tick.Stop()
	for {
		if Enabled(s) {
			_ = beat(s)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func ideOpen(s *store.Store, now time.Time) bool {
	at, err := s.StateTime(ideFile)
	return err == nil && now.Sub(at) <= staleAge
}

// Active reports whether the agent must stop at each change.
func Active(s *store.Store, now time.Time) bool {
	return Enabled(s) && ideOpen(s, now)
}

// Outcome is how a wait ended.
type Outcome int

const (
	Nothing     Outcome = iota // nothing was waiting for an answer
	Approved                   // every explanation was approved
	Corrections                // the user asked to change something
	Closed                     // the IDE closed before an answer
	Off                        // the user turned the step mode off
)

type Reply struct {
	Outcome     Outcome
	Corrections []model.Annotation
}

// Waiter waits for the user. Its times are fields so tests can shorten them.
type Waiter struct {
	Store *store.Store
	Poll  time.Duration
	Grace time.Duration // how long the IDE may look closed (a restart, a suspended laptop)

	waiting func() // tests: called once the explanations to wait for are known
}

func NewWaiter(s *store.Store) *Waiter {
	return &Waiter{Store: s, Poll: 300 * time.Millisecond, Grace: 10 * time.Second}
}

func inTurn(a model.Annotation, t changes.Turn) bool {
	return a.SessionID == t.SessionID && a.PromptID == t.PromptID
}

func open(a model.Annotation) bool {
	return a.Status == model.StatusPending || a.Status == model.StatusRead
}

// Wait returns when the user has answered every explanation of the turn. A
// correction is reported once: it is marked as sent.
func (w *Waiter) Wait(ctx context.Context, t changes.Turn) (Reply, error) {
	all, err := w.Store.Annotations()
	if err != nil {
		return Reply{}, err
	}
	var mine []string // explanations this call answers for
	for _, a := range all {
		if inTurn(a, t) && (open(a) || a.Status == model.StatusChanges && !a.FeedbackSent) {
			mine = append(mine, a.ID)
		}
	}
	if len(mine) == 0 {
		return Reply{Outcome: Nothing}, nil
	}
	if w.waiting != nil {
		w.waiting()
	}
	parent := os.Getppid()
	var closedFor time.Duration
	for {
		waiting := false
		var corrections []model.Annotation
		for _, id := range mine {
			a, err := w.Store.Annotation(id)
			if errors.Is(err, fs.ErrNotExist) {
				continue // deleted: nothing left to answer
			}
			if err != nil {
				return Reply{}, err
			}
			if open(a) {
				waiting = true
				break
			}
			if a.Status == model.StatusChanges {
				corrections = append(corrections, a)
			}
		}
		if !waiting {
			if len(corrections) == 0 {
				return Reply{Outcome: Approved}, nil
			}
			return sent(w.Store, corrections)
		}
		if !Enabled(w.Store) {
			return Reply{Outcome: Off}, nil
		}
		if ideOpen(w.Store, time.Now()) {
			closedFor = 0
		} else if closedFor += w.Poll; closedFor > w.Grace {
			return Reply{Outcome: Closed}, nil
		}
		if os.Getppid() != parent { // the agent is gone: do not linger
			return Reply{}, errors.New("the agent exited while waiting for the user")
		}
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-time.After(w.Poll):
		}
	}
}

func sent(s *store.Store, corrections []model.Annotation) (Reply, error) {
	for _, a := range corrections {
		a.FeedbackSent = true
		if err := s.SaveAnnotation(a); err != nil {
			return Reply{}, err
		}
	}
	return Reply{Outcome: Corrections, Corrections: corrections}, nil
}

// Leftover returns the corrections of a session that no wait delivered: the
// user wrote them after the agent had ended its turn.
func Leftover(s *store.Store, session string) (Reply, error) {
	all, err := s.Annotations()
	if err != nil {
		return Reply{}, err
	}
	var corrections []model.Annotation
	for _, a := range all {
		if a.SessionID == session && a.Status == model.StatusChanges && !a.FeedbackSent {
			corrections = append(corrections, a)
		}
	}
	if len(corrections) == 0 {
		return Reply{}, nil
	}
	return sent(s, corrections)
}

// Message tells the agent what the user answered.
func (r Reply) Message() string {
	switch r.Outcome {
	case Approved:
		return "Vergil step mode: the user read and approved this change. Go on with the next one, if any."
	case Closed:
		return "Vergil step mode: the user closed the IDE before approving. Stop here and ask in the chat how to go on."
	case Off:
		return "Vergil: the user turned the step mode off. Go on without stopping at each change, and explain the remaining changes with one annotate call at the end."
	case Corrections:
		var b strings.Builder
		b.WriteString("Vergil step mode: the user read the change and asks for a correction before you go on:\n")
		for _, a := range r.Corrections {
			name := a.Anchor.Symbol
			if name == "" {
				name = "top level"
			}
			fmt.Fprintf(&b, "- %s (%s): %s\n", a.Anchor.File, name, a.Feedback)
		}
		b.WriteString("Make the correction, then call annotate again for it. If it is a question, or you disagree, answer in the chat and stop.")
		return b.String()
	}
	return ""
}

// Instructions are given to the agent with each request while the mode is on.
const Instructions = "Vergil step mode is on: the user approves each change in the IDE before you make the next. " +
	"Make one small edit at a time, never several in one message. After each edit call annotate for it, instead of once at the end of the turn; " +
	"the user's answer comes back with its result."
