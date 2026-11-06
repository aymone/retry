package retry_test

import (
	"fmt"
	"time"

	"github.com/aymone/retry"
)

func ExamplePolicy_Decide() {
	p := retry.DefaultPolicy()
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	// Second consecutive transient failure, one minute into the streak.
	d := p.Decide(retry.ClassTransient, 2, first, first.Add(time.Minute), nil)
	fmt.Println(d.Retry, d.Next.Format(time.Kitchen), d.Deadline.Format(time.Kitchen))
	// Output: true 12:02PM 12:00AM
}

func ExamplePolicy_Decide_poison() {
	p := retry.DefaultPolicy()
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	d := p.Decide(retry.ClassUnknown, 5, first, first.Add(time.Hour), nil)
	fmt.Println(d.Retry, d.Poison)
	// Output: false true
}

func ExamplePolicy_DecideWithin() {
	p := retry.DefaultPolicy()
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clientDeadline := first.Add(time.Minute)

	// Next transient retry would be at +90s, past the client's deadline.
	d := p.DecideWithin(retry.ClassTransient, 2, first, first.Add(30*time.Second), nil, &clientDeadline)
	fmt.Println(d.Retry, d.DeadlineExceeded)
	// Output: false true
}

func ExamplePolicy_custom() {
	p := retry.DefaultPolicy()
	p["rate_limited"] = retry.Rule{
		Backoff: []time.Duration{time.Second, 10 * time.Second, time.Minute},
		Budget:  time.Hour,
	}
	delete(p, retry.ClassUnknown) // treat unclassified failures as terminal

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	fmt.Println(p.Decide("rate_limited", 3, now, now, nil).Next.Sub(now))
	fmt.Println(p.Decide(retry.ClassUnknown, 1, now, now, nil).Retry)
	// Output:
	// 1m0s
	// false
}
