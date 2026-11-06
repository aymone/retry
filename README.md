# retry

[![Go Reference](https://pkg.go.dev/badge/github.com/aymone/retry.svg)](https://pkg.go.dev/github.com/aymone/retry)
[![CI](https://github.com/aymone/retry/actions/workflows/ci.yml/badge.svg)](https://github.com/aymone/retry/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/aymone/retry)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Stateless retry decisions for Go, with zero dependencies.

Libraries like `backoff` or `retry-go` sleep and call again inside one
process. `retry` is for the other case: the attempt state lives in a **database
row or a queue message**, each attempt may run in a different worker, and you
need to know *whether*, *when* and *until when* to try again. It only decides;
you persist the decision and act on it.

```sh
go get github.com/aymone/retry
```

## How it works

1. Classify the failure into a `Class`: `pending`, `transient`, `unknown`,
   `permanent`, or your own (`"rate_limited"`).
2. Call `Decide` with the attempt count of the current streak, when the
   streak started, the current time and the stored deadline.
3. Persist `Decision.Next` and `Decision.Deadline`; retry when `Next` comes.

```go
p := retry.DefaultPolicy()

d := p.Decide(retry.ClassTransient, row.Attempts, row.StreakStartedAt, time.Now(), row.DeadlineAt)
switch {
case d.Retry:
    row.NextAttemptAt, row.DeadlineAt = d.Next, &d.Deadline // run again at d.Next
case d.Poison:
    row.Status = "poison" // attempt cap reached: dead-letter it
default:
    row.Status = "failed" // budget exhausted or terminal class
}
```

| Decision field | Meaning |
|---|---|
| `Retry` | schedule another attempt at `Next` |
| `Next` | when to retry |
| `Deadline` | streak hard stop; set once, store it and pass it back so it is never extended |
| `Poison` | `MaxAttempts` reached; wins over every deadline |
| `DeadlineExceeded` | `DecideWithin` refused because of your outer limit, not the class budget |

## Default policy

| Class | Backoff | Budget | Attempt cap |
|---|---|---|---|
| `pending` | every 5s (polls once more past the deadline) | 30m | - |
| `transient` | 30s, 1m, 2m, 5m, then every 15m | 12h | - |
| `unknown` | 1m, 5m, 15m, then every 30m | 12h | poison on 5th failure |
| `ok`, `permanent`, anything else | terminal | | |

Values come from production use; tune them freely:

```go
p := retry.DefaultPolicy() // fresh copy, safe to modify
p["rate_limited"] = retry.Rule{
    Backoff: []time.Duration{time.Second, 10 * time.Second, time.Minute}, // last repeats
    Budget:  time.Hour,
}
delete(p, retry.ClassUnknown) // make unclassified failures terminal
```

## Outer limits

`DecideWithin` caps any decision by a deadline you own: a client-requested
deadline, a maximum lifetime for the whole job, and so on. The cap only refuses
retries, it never grants one.

```go
limit := job.CreatedAt.Add(24 * time.Hour)
d := p.DecideWithin(class, attempts, streakStart, time.Now(), storedDeadline, &limit)
```

## Streaks

A streak is a run of consecutive failures of the **same class**. When the class
changes, start a new streak: `attempts = 1`, `firstFailure = now`,
`deadline = nil`. Combine with `DecideWithin` and a lifetime limit so
alternating classes cannot retry forever.

## License

[MIT](LICENSE)
