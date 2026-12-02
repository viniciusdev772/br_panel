package docker

import (
	"context"
	"net/http"
	"time"
)

// dfTTL is how long DiskUsage serves a cached answer: /system/df walks every layer and volume
// and is slow on big hosts, so pages never trigger it on each refresh.
const dfTTL = 60 * time.Second

// DiskUsage is the part of GET /system/df the panel shows.
type DiskUsage struct {
	LayersSize int64 `json:"LayersSize"`
	Images     []struct {
		ID         string   `json:"Id"`
		RepoTags   []string `json:"RepoTags"`
		Size       int64    `json:"Size"`
		SharedSize int64    `json:"SharedSize"`
		Containers int      `json:"Containers"`
	} `json:"Images"`
	Containers []struct {
		ID     string   `json:"Id"`
		Names  []string `json:"Names"`
		SizeRw int64    `json:"SizeRw"`
	} `json:"Containers"`
	Volumes []struct {
		Name      string `json:"Name"`
		UsageData *struct {
			Size     int64 `json:"Size"`
			RefCount int64 `json:"RefCount"`
		} `json:"UsageData"`
	} `json:"Volumes"`
	BuildCache []struct {
		ID     string `json:"ID"`
		Type   string `json:"Type"`
		Size   int64  `json:"Size"`
		InUse  bool   `json:"InUse"`
		Shared bool   `json:"Shared"`
	} `json:"BuildCache"`
}

// ImagesSize sums the size of the images; VolumesSize and BuildCacheSize likewise.
func (d DiskUsage) ImagesSize() (n int64) {
	for _, i := range d.Images {
		n += i.Size
	}
	return n
}

// VolumesSize sums the volumes (volumes with unknown usage count as 0).
func (d DiskUsage) VolumesSize() (n int64) {
	for _, v := range d.Volumes {
		if v.UsageData != nil && v.UsageData.Size > 0 {
			n += v.UsageData.Size
		}
	}
	return n
}

// BuildCacheSize sums the build cache entries.
func (d DiskUsage) BuildCacheSize() (n int64) {
	for _, b := range d.BuildCache {
		n += b.Size
	}
	return n
}

// DiskUsage returns the daemon's disk usage, cached for 60 seconds; refresh forces a new read
// (an explicit button, never a page refresh).
func (c *Client) DiskUsage(ctx context.Context, refresh bool) (DiskUsage, error) {
	c.dfMu.Lock()
	if !refresh && c.dfVal != nil && time.Since(c.dfAt) < dfTTL {
		v := *c.dfVal
		c.dfMu.Unlock()
		return v, nil
	}
	// One request serves everybody: the mutex only guards the cache and this pointer, never the
	// slow call, so each caller can leave when its own ctx ends. The request runs on a context of
	// its own (a caller that gives up must not cancel it for the others).
	call := c.dfRun
	if call == nil {
		call = &dfCall{done: make(chan struct{})}
		c.dfRun = call
		go c.runDF(ctx, call)
	}
	c.dfMu.Unlock()
	select {
	case <-call.done:
		return call.val, call.err
	case <-ctx.Done():
		return DiskUsage{}, ctx.Err()
	}
}

// dfCall is one /system/df request in flight.
type dfCall struct {
	done chan struct{}
	val  DiskUsage
	err  error
}

func (c *Client) runDF(parent context.Context, call *dfCall) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Minute)
	defer cancel()
	call.err = c.do(ctx, request{method: http.MethodGet, path: "/system/df"}, &call.val)
	c.dfMu.Lock()
	if call.err == nil {
		v := call.val
		c.dfVal, c.dfAt = &v, time.Now()
	}
	c.dfRun = nil
	c.dfMu.Unlock()
	close(call.done)
}
