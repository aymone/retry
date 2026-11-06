package retry

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func at(d time.Duration) *time.Time { x := t0.Add(d); return &x }

func TestTerminalClasses(t *testing.T) {
	p := DefaultPolicy()
	for _, c := range []Class{ClassOK, ClassPermanent, "not_in_policy"} {
		if d := p.Decide(c, 1, t0, t0, nil); d != (Decision{}) {
			t.Errorf("%s: %+v, want zero Decision", c, d)
		}
	}
}

func TestPending(t *testing.T) {
	p := DefaultPolicy()
	now := t0.Add(time.Minute)
	d := p.Decide(ClassPending, 1, t0, now, nil)
	if !d.Retry || d.Poison || !d.Next.Equal(now.Add(5*time.Second)) || !d.Deadline.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("pending: %+v", d)
	}
	// Polls past the deadline while now is before it.
	if d := p.Decide(ClassPending, 1, t0, t0.Add(30*time.Minute-2*time.Second), nil); !d.Retry {
		t.Fatalf("pending just before deadline: %+v", d)
	}
	if d := p.Decide(ClassPending, 1, t0, t0.Add(30*time.Minute), nil); d.Retry {
		t.Fatalf("pending at deadline: %+v", d)
	}
}

func TestBackoffSchedules(t *testing.T) {
	p := DefaultPolicy()
	now := t0.Add(time.Hour)
	cases := []struct {
		class    Class
		attempts int
		wait     time.Duration
		poison   bool
	}{
		{ClassTransient, 1, 30 * time.Second, false},
		{ClassTransient, 2, time.Minute, false},
		{ClassTransient, 3, 2 * time.Minute, false},
		{ClassTransient, 4, 5 * time.Minute, false},
		{ClassTransient, 5, 15 * time.Minute, false},
		{ClassTransient, 6, 15 * time.Minute, false},
		{ClassUnknown, 1, time.Minute, false},
		{ClassUnknown, 2, 5 * time.Minute, false},
		{ClassUnknown, 3, 15 * time.Minute, false},
		{ClassUnknown, 4, 30 * time.Minute, false},
		{ClassUnknown, 5, 0, true},
		{ClassUnknown, 6, 0, true},
	}
	for _, c := range cases {
		d := p.Decide(c.class, c.attempts, t0, now, nil)
		if c.poison {
			if !d.Poison || d.Retry {
				t.Errorf("%s #%d: %+v, want poison", c.class, c.attempts, d)
			}
			continue
		}
		if !d.Retry || d.Poison || !d.Next.Equal(now.Add(c.wait)) || !d.Deadline.Equal(t0.Add(12*time.Hour)) {
			t.Errorf("%s #%d: %+v, want retry in %s", c.class, c.attempts, d, c.wait)
		}
	}
}

func TestDeadlines(t *testing.T) {
	p := DefaultPolicy()

	if d := p.Decide(ClassTransient, 1, t0, t0.Add(time.Hour), at(2*time.Hour)); !d.Deadline.Equal(*at(2 * time.Hour)) {
		t.Errorf("stored deadline not reused: %+v", d)
	}
	if d := p.Decide(ClassTransient, 100, t0, t0.Add(11*time.Hour+50*time.Minute), nil); d.Retry {
		t.Errorf("next past deadline should not retry: %+v", d)
	}
	if d := p.Decide(ClassUnknown, 5, t0, t0.Add(13*time.Hour), nil); !d.Poison || d.Retry {
		t.Errorf("poison should win over deadline: %+v", d)
	}
}

func TestCustomRules(t *testing.T) {
	p := Policy{
		"rate_limited": {Backoff: []time.Duration{time.Second, 10 * time.Second}},
		"instant":      {},
	}
	// No budget: never times out.
	if d := p.Decide("rate_limited", 99, t0, t0.Add(1000*time.Hour), nil); !d.Retry || !d.Deadline.IsZero() || !d.Next.Equal(t0.Add(1000*time.Hour+10*time.Second)) {
		t.Errorf("no budget: %+v", d)
	}
	// attempts < 1 is treated as the first attempt.
	if d := p.Decide("rate_limited", 0, t0, t0, nil); !d.Next.Equal(t0.Add(time.Second)) {
		t.Errorf("attempts 0: %+v", d)
	}
	// Empty backoff retries immediately.
	if d := p.Decide("instant", 3, t0, t0, nil); !d.Retry || !d.Next.Equal(t0) {
		t.Errorf("empty backoff: %+v", d)
	}
}

func TestDefaultPolicyIsACopy(t *testing.T) {
	a := DefaultPolicy()
	delete(a, ClassPending)
	if _, ok := DefaultPolicy()[ClassPending]; !ok {
		t.Fatal("DefaultPolicy shares state between calls")
	}
}

func TestDecideWithin(t *testing.T) {
	p := DefaultPolicy()

	if got, want := p.DecideWithin(ClassTransient, 1, t0, t0, nil, nil), p.Decide(ClassTransient, 1, t0, t0, nil); got != want {
		t.Fatalf("no cap: %+v, want %+v", got, want)
	}

	d := p.DecideWithin(ClassTransient, 1, t0, t0, nil, at(time.Minute))
	if !d.Retry || !d.Next.Equal(t0.Add(30*time.Second)) || !d.Deadline.Equal(t0.Add(time.Minute)) || d.DeadlineExceeded {
		t.Fatalf("within cap: %+v", d)
	}

	d = p.DecideWithin(ClassTransient, 2, t0, t0.Add(30*time.Second), at(time.Minute), at(time.Minute))
	if d.Retry || !d.DeadlineExceeded || d.Poison {
		t.Fatalf("next past cap: %+v", d)
	}

	d = p.DecideWithin(ClassTransient, 1, t0, t0.Add(time.Minute), nil, at(time.Minute))
	if d.Retry || !d.DeadlineExceeded {
		t.Fatalf("now at cap: %+v", d)
	}

	d = p.DecideWithin(ClassPending, 10, t0, t0.Add(57*time.Second), nil, at(time.Minute))
	if d.Retry || !d.DeadlineExceeded {
		t.Fatalf("pending past cap: %+v", d)
	}
	d = p.DecideWithin(ClassPending, 10, t0, t0.Add(50*time.Second), nil, at(time.Minute))
	if !d.Retry || !d.Deadline.Equal(t0.Add(time.Minute)) {
		t.Fatalf("pending within cap: %+v", d)
	}

	if got, want := p.DecideWithin(ClassTransient, 1, t0, t0, nil, at(48*time.Hour)), p.Decide(ClassTransient, 1, t0, t0, nil); got != want {
		t.Fatalf("far cap: %+v, want %+v", got, want)
	}

	d = p.DecideWithin(ClassUnknown, 5, t0, t0.Add(59*time.Second), nil, at(time.Minute))
	if !d.Poison || d.DeadlineExceeded {
		t.Fatalf("poison: %+v", d)
	}

	if d := p.DecideWithin(ClassPermanent, 1, t0, t0.Add(2*time.Minute), nil, at(time.Minute)); d != (Decision{}) {
		t.Fatalf("permanent: %+v", d)
	}

	// Stored deadline already equal to the cap: refusal is the cap's.
	d = p.DecideWithin(ClassTransient, 1, t0, t0.Add(time.Minute), at(time.Minute), at(time.Minute))
	if d.Retry || !d.DeadlineExceeded {
		t.Fatalf("stored capped deadline: %+v", d)
	}
}
