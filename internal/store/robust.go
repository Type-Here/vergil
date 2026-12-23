package store

import (
	"errors"
	"math/rand/v2"
	"os"
	"time"
)

// On Windows a file that another process (or goroutine) has open cannot be
// replaced, read while it is being replaced, or removed: the IDE watching
// .vergil/, the hooks and the step-mode poller all touch the same files.
// These helpers retry such transient errors for a short while, like
// cmd/go/internal/robustio. On other systems they are the plain calls.

const retryTimeout = 2 * time.Second

func retry(f func() error) error {
	start := time.Now()
	delay := time.Millisecond
	for {
		err := f()
		if err == nil || !isTransient(err) || time.Since(start) >= retryTimeout {
			return err
		}
		time.Sleep(delay/2 + rand.N(delay/2+1)) // jitter: two writers do not retry in step
		delay = min(2*delay, 100*time.Millisecond)
	}
}

func rename(oldpath, newpath string) error {
	return retry(func() error { return os.Rename(oldpath, newpath) })
}

func readFile(name string) ([]byte, error) {
	var b []byte
	err := retry(func() error {
		var err error
		b, err = os.ReadFile(name)
		return err
	})
	return b, err
}

func remove(name string) error {
	return retry(func() error { return os.Remove(name) })
}

// errorsIsAny reports whether err matches any of targets.
func errorsIsAny(err error, targets ...error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}
