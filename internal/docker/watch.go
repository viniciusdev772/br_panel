package docker

import (
	"context"
	"time"
)

// WatchOpts tunes Watch.
type WatchOpts struct {
	Filter EventFilter
	// Backoff is the pause before reconnect number attempt (1, 2, ...). Default: 1s doubling up to
	// 30s. The attempt counter restarts after a connection that delivered events.
	Backoff func(attempt int) time.Duration
	// Sleep waits d or until ctx ends (returns false when ctx ended). Replaced in tests.
	Sleep func(ctx context.Context, d time.Duration) bool
	// Now is the clock (tests).
	Now func() time.Time
	// OnError is told about every dropped connection (before the pause).
	OnError func(err error)
}

func defaultBackoff(attempt int) time.Duration {
	d := time.Second << min(max(attempt-1, 0), 5)
	return min(d, 30*time.Second)
}

func realSleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Watch streams daemon events to fn until ctx ends. When the stream drops (daemon restart,
// network hiccup) it reconnects after a growing pause, asking only for events since the last one
// it delivered, so a restart of Docker loses nothing and repeats nothing. fn runs on the watcher's
// goroutine and must be quick.
func Watch(ctx context.Context, c *Client, o WatchOpts, fn func(Event)) {
	if o.Backoff == nil {
		o.Backoff = defaultBackoff
	}
	if o.Sleep == nil {
		o.Sleep = realSleep
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	f := o.Filter
	if f.Since.IsZero() {
		f.Since = now() // replay what happens between a drop and the reconnection
	}
	attempt := 0
	for ctx.Err() == nil {
		got := false
		err := c.Events(ctx, f, func(ev Event) {
			got = true
			f.Since = ev.At().Add(time.Nanosecond)
			fn(ev)
		})
		if ctx.Err() != nil {
			return
		}
		if got {
			attempt = 0
		}
		attempt++
		if o.OnError != nil && err != nil {
			o.OnError(err)
		}
		if !o.Sleep(ctx, o.Backoff(attempt)) {
			return
		}
	}
}
