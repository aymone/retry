// Package retry decides whether, when and until when a failed operation
// should be retried, without running anything.
//
// Loop-based retry libraries sleep and call again inside one process. This
// package is for the other case: the attempt state lives in a database row or
// a queue message, each attempt may run in a different process, and the
// caller stores Decision.Next and Decision.Deadline and acts on them later.
// Every function is pure: time is passed in, nothing is slept or scheduled.
//
// Failures are classified into a Class first; a Policy maps each Class to a
// Rule (backoff schedule, time budget, attempt cap). A Class with no Rule is
// terminal.
package retry

import "time"

// Class is the kind of outcome an attempt had. Callers classify their own
// errors into it; custom classes (e.g. "rate_limited") are fine.
type Class string

// Built-in classes. ClassOK and ClassPermanent have no Rule in DefaultPolicy,
// so they never retry.
const (
	ClassOK        Class = "ok"
	ClassPending   Class = "pending"   // accepted, not done yet: poll
	ClassTransient Class = "transient" // known retryable (timeout, 503, ...)
	ClassUnknown   Class = "unknown"   // unclassified failure: retry, but cap attempts
	ClassPermanent Class = "permanent" // will never succeed (400, not found, ...)
)

// Rule is the retry behavior for one Class.
type Rule struct {
	// Backoff[n-1] is the wait after the n-th consecutive failure; the last
	// entry repeats for every later attempt. Empty means retry immediately.
	Backoff []time.Duration

	// Budget is how long after the first failure of the streak retries may
	// continue (the streak deadline). Zero means no class deadline.
	Budget time.Duration

	// MaxAttempts, when > 0, makes the failure that reaches it poison:
	// no retry, regardless of deadline.
	MaxAttempts int

	// PollPastDeadline schedules a retry even when Next lands after the
	// deadline, as long as now is still before it. Useful for polling, where
	// one last check after the budget is cheap and may succeed.
	PollPastDeadline bool
}

// Policy maps each retryable Class to its Rule. A Class not in the Policy is
// terminal: Decide returns a zero Decision for it.
type Policy map[Class]Rule

// DefaultPolicy returns a new Policy with production-tested defaults:
//
//   - pending:   poll every 5s for up to 30m
//   - transient: 30s, 1m, 2m, 5m, then every 15m, for up to 12h
//   - unknown:   1m, 5m, 15m, 30m, poison on the 5th failure (~51m), up to 12h
//
// The returned map is a fresh copy, safe to modify.
func DefaultPolicy() Policy {
	return Policy{
		ClassPending: {
			Backoff:          []time.Duration{5 * time.Second},
			Budget:           30 * time.Minute,
			PollPastDeadline: true,
		},
		ClassTransient: {
			Backoff: []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute},
			Budget:  12 * time.Hour,
		},
		ClassUnknown: {
			Backoff:     []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute},
			Budget:      12 * time.Hour,
			MaxAttempts: 5,
		},
	}
}

// Decision is the outcome of Decide. Persist Next and Deadline with the
// attempt state; Deadline is set once per streak and never extended.
type Decision struct {
	Retry    bool      // schedule another attempt at Next
	Next     time.Time // when to retry; zero when Retry is false
	Deadline time.Time // streak hard stop; zero when there is none
	Poison   bool      // MaxAttempts reached; Retry is false
	// DeadlineExceeded is set by DecideWithin when the retry is refused
	// because of the caller's limit, not the class budget.
	DeadlineExceeded bool
}

// Decide evaluates p for an attempt that just ended with class.
//
// attempts is the number of consecutive failures of this class, counting the
// one that just happened (1-based). firstFailure is when the streak started.
// deadline is the streak deadline stored by a previous Decide: when non-nil
// it is reused as-is; when nil a new one is derived from Rule.Budget.
// Start a new streak (attempts=1, deadline=nil) when the class changes.
func (p Policy) Decide(class Class, attempts int, firstFailure, now time.Time, deadline *time.Time) Decision {
	rule, ok := p[class]
	if !ok {
		return Decision{}
	}

	var dl time.Time
	switch {
	case deadline != nil:
		dl = *deadline
	case rule.Budget > 0:
		dl = firstFailure.Add(rule.Budget)
	}

	// Poison wins over the deadline: an exhausted attempt cap is reported
	// as poison even when the deadline has also passed.
	if rule.MaxAttempts > 0 && attempts >= rule.MaxAttempts {
		return Decision{Deadline: dl, Poison: true}
	}
	if !dl.IsZero() && !now.Before(dl) {
		return Decision{Deadline: dl}
	}

	next := now.Add(rule.backoff(attempts))
	if !dl.IsZero() && next.After(dl) && !rule.PollPastDeadline {
		return Decision{Deadline: dl}
	}
	return Decision{Retry: true, Next: next, Deadline: dl}
}

func (r Rule) backoff(attempts int) time.Duration {
	if len(r.Backoff) == 0 {
		return 0
	}
	i := attempts - 1
	if i < 0 {
		i = 0
	}
	if i >= len(r.Backoff) {
		i = len(r.Backoff) - 1
	}
	return r.Backoff[i]
}

// DecideWithin is Decide capped by limit, an outer deadline the caller owns
// (a client-requested deadline, a maximum lifetime for the whole job, ...).
// A nil limit makes it identical to Decide.
//
// The returned Deadline becomes the earlier of the class deadline and limit,
// so persisting it enforces the cap on later calls too. DeadlineExceeded is
// set, with Retry false, when:
//   - now is at or past limit;
//   - the retry Decide scheduled would be due strictly after limit (a retry
//     due exactly at limit is kept);
//   - Decide refused because the streak deadline passed and that deadline
//     is limit (a stored deadline already holding the capped value).
//
// A refusal by an earlier class deadline stays a plain refusal. Terminal
// and poison outcomes are returned unchanged: the cap only ever refuses a
// retry, it never grants one.
func (p Policy) DecideWithin(class Class, attempts int, firstFailure, now time.Time, deadline, limit *time.Time) Decision {
	d := p.Decide(class, attempts, firstFailure, now, deadline)
	if _, retryable := p[class]; limit == nil || !retryable || d.Poison {
		return d
	}
	if d.Deadline.IsZero() || limit.Before(d.Deadline) {
		d.Deadline = *limit
	}
	switch {
	case !now.Before(*limit) || (d.Retry && d.Next.After(*limit)):
		d.Retry = false
		d.Next = time.Time{}
		d.DeadlineExceeded = true
	case !d.Retry && d.Deadline.Equal(*limit):
		d.DeadlineExceeded = true
	}
	return d
}
