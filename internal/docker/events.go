package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Event is one daemon event (container start/die/oom/health_status, image pull, ...).
type Event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"` // "health_status: unhealthy" has the status after the colon
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
	Time     int64 `json:"time"`
	TimeNano int64 `json:"timeNano"`
}

// At is the event's time.
func (e Event) At() time.Time {
	if e.TimeNano > 0 {
		return time.Unix(0, e.TimeNano)
	}
	return time.Unix(e.Time, 0)
}

// EventFilter narrows Events. Empty slices match everything.
type EventFilter struct {
	Types   []string // "container", "image", "network", "volume", ...
	Actions []string // "start", "die", "oom", "health_status", ...
	Labels  []string // "brpanel.managed=1" or just "brpanel.app"
	// Since replays events from this time, with nanosecond precision and inclusive. To reconnect
	// without seeing the last event again, pass lastEvent.At().Add(time.Nanosecond).
	Since time.Time
}

// Events streams daemon events to fn until ctx ends (nil error) or the connection drops (an
// error: the caller reconnects with Since set to the last event it saw, after a pause).
func (c *Client) Events(ctx context.Context, f EventFilter, fn func(Event)) error {
	q := url.Values{}
	filters := map[string][]string{}
	if len(f.Types) > 0 {
		filters["type"] = f.Types
	}
	if len(f.Actions) > 0 {
		filters["event"] = f.Actions
	}
	if len(f.Labels) > 0 {
		filters["label"] = f.Labels
	}
	if s := filtersJSON(filters); s != "" {
		q.Set("filters", s)
	}
	if !f.Since.IsZero() {
		// Fractional seconds: whole seconds would replay every event of the last second seen.
		// Integer arithmetic: a float64 cannot hold nanoseconds of a current Unix time.
		ns := f.Since.UnixNano()
		q.Set("since", fmt.Sprintf("%d.%09d", ns/1e9, ns%1e9))
	}
	resp, err := c.stream(ctx, request{method: http.MethodGet, path: "/events", query: q})
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		fn(ev)
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return io.ErrUnexpectedEOF
}
