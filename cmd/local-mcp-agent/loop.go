// This file implements the agent's main loop: repeatedly long-poll the
// relay for the next job, execute it, and post the result back. Network
// errors talking to the relay back off exponentially (capped) rather than
// hot-looping against a down/unreachable backend; an empty poll (no job
// currently queued) retries immediately, since that's an ordinary,
// expected outcome of a long-poll request, not a failure.
package main

import (
	"context"
	"time"
)

// JobPoller is the subset of RelayClient this loop needs to fetch jobs --
// an interface so tests can substitute a fake relay.
type JobPoller interface {
	NextJob(ctx context.Context) (*Job, error)
}

// ResultPoster is the subset of RelayClient this loop needs to report
// results.
type ResultPoster interface {
	PostResult(ctx context.Context, result JobResult) error
}

// RelayAPI is everything this loop needs from a relay client.
type RelayAPI interface {
	JobPoller
	ResultPoster
}

// Executor runs a single Job and reports its outcome.
type Executor interface {
	Execute(ctx context.Context, job Job) JobResult
}

// Backoff computes successive, capped, exponentially increasing wait
// durations for retrying after a relay-communication failure. The zero
// value is not usable -- construct one via NewBackoff.
type Backoff struct {
	min, max, cur time.Duration
}

// NewBackoff returns a Backoff starting at 1s and capping at 30s.
func NewBackoff() *Backoff {
	return &Backoff{min: time.Second, max: 30 * time.Second}
}

// Next returns the next wait duration and advances the backoff (doubling,
// capped at max) for the following call.
func (b *Backoff) Next() time.Duration {
	if b.cur <= 0 {
		b.cur = b.min
	}
	d := b.cur
	b.cur *= 2
	if b.cur > b.max {
		b.cur = b.max
	}
	return d
}

// Reset returns the backoff to its starting state, called after any
// successful relay request so a single transient failure doesn't leave
// later, unrelated failures starting from an already-large wait.
func (b *Backoff) Reset() {
	b.cur = 0
}

// sleeper waits for d, or until ctx is done, whichever comes first -- a
// plain function type so tests can substitute an instant no-op instead of
// actually sleeping.
type sleeper func(ctx context.Context, d time.Duration)

// ctxSleep is the real sleeper used in production.
func ctxSleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// RunLoop runs the agent's main loop until ctx is canceled. logf receives
// one line per notable event (a poll/post error, each with its retry
// delay) -- log.Printf's signature, so main() can pass that directly.
func RunLoop(ctx context.Context, relay RelayAPI, exec Executor, backoff *Backoff, logf func(format string, args ...any)) {
	runLoop(ctx, relay, exec, backoff, logf, ctxSleep)
}

func runLoop(ctx context.Context, relay RelayAPI, exec Executor, backoff *Backoff, logf func(format string, args ...any), sleep sleeper) {
	for {
		if ctx.Err() != nil {
			return
		}

		job, err := relay.NextJob(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d := backoff.Next()
			logf("local-mcp-agent: poll error, retrying in %s: %v", d, err)
			sleep(ctx, d)
			continue
		}
		backoff.Reset()

		if job == nil {
			// No job currently queued -- an ordinary long-poll outcome,
			// not a failure. Retry immediately.
			continue
		}

		result := exec.Execute(ctx, *job)

		if err := relay.PostResult(ctx, result); err != nil {
			if ctx.Err() != nil {
				return
			}
			d := backoff.Next()
			logf("local-mcp-agent: posting result for job %s, retrying in %s: %v", job.ID, d, err)
			sleep(ctx, d)
			continue
		}
		backoff.Reset()
	}
}
