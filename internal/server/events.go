package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// The new interface keeps one Server-Sent Events stream per tab instead of the classic pages'
// several polls (overview every 5 s, deploy log every 2 s). The overview is computed once for all
// open tabs by liveHub and only sent when it changed; the deploy log is tailed per stream.

const (
	liveEvery      = 5 * time.Second
	liveLogEvery   = time.Second
	liveHeartbeat  = 25 * time.Second // keeps proxies from closing an idle stream
	maxLiveStreams = 32               // one admin, a few tabs: anything above is a leak or abuse
)

// liveHub shares one overview loop among every open stream; it stops when the last one closes.
type liveHub struct {
	mu      sync.Mutex
	subs    map[chan []byte]struct{}
	running bool
	last    []byte
}

// subscribe registers a stream and returns the latest overview, if any, to send right away.
func (h *liveHub) subscribe(compute func() []byte) (chan []byte, []byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= maxLiveStreams {
		return nil, nil, false
	}
	if h.subs == nil {
		h.subs = map[chan []byte]struct{}{}
	}
	ch := make(chan []byte, 1)
	h.subs[ch] = struct{}{}
	if !h.running {
		h.running = true
		go h.loop(compute)
	}
	return ch, h.last, true
}

func (h *liveHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

func (h *liveHub) loop(compute func() []byte) {
	t := time.NewTicker(liveEvery)
	defer t.Stop()
	for {
		b := compute()
		h.mu.Lock()
		if len(h.subs) == 0 {
			h.running, h.last = false, nil
			h.mu.Unlock()
			return
		}
		if !bytes.Equal(b, h.last) {
			h.last = b
			for ch := range h.subs {
				select { // a slow stream gets the newest overview, never a backlog
				case <-ch:
				default:
				}
				ch <- b
			}
		}
		h.mu.Unlock()
		<-t.C
	}
}

// overviewJSON is the same document as GET /api/overview.
func (s *Server) overviewJSON() []byte {
	b, _ := json.Marshal(map[string]any{
		"host":   sysinfo.ReadHost(s.cfg.DataDir, runtime.NumCPU()),
		"res":    s.overview(),
		"cache":  s.dep.Cache.Total(),
		"events": s.store.Events(30),
	})
	return b
}

// logTail follows a deploy log file, restarting from the top when a new deploy truncates it.
type logTail struct {
	path string
	off  int64
	head string // the first bytes of the log ("== deploy de X iniciado em <time> …"): a new deploy changes them
}

const (
	maxLogChunk = 64 << 10
	logHeadLen  = 128
)

func (t *logTail) read() (text string, reset bool) {
	f, err := os.Open(t.path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", false
	}
	// A new deploy truncates the file and starts over; within one tick it may already have written
	// past the old offset, so the size alone does not tell. The first line carries the start time.
	hb := make([]byte, logHeadLen)
	n, _ := io.ReadFull(f, hb)
	head := string(hb[:n])
	if st.Size() < t.off || (t.head != "" && !strings.HasPrefix(head, t.head) && !strings.HasPrefix(t.head, head)) {
		t.off, reset = 0, true
	}
	if reset || len(head) >= len(t.head) {
		t.head = head
	}
	if st.Size()-t.off > maxLogChunk { // joining late: the tail is what matters
		t.off = st.Size() - maxLogChunk
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return "", false
	}
	b, _ := io.ReadAll(io.LimitReader(f, maxLogChunk))
	t.off += int64(len(b))
	return string(b), reset
}

// logEvent is one step of the deploy log of the app the page is looking at.
type logEvent struct {
	Text      string `json:"text"`
	Deploying bool   `json:"deploying"`
	Status    string `json:"status"`
	Reset     bool   `json:"reset,omitempty"` // the log restarted: clear what is on screen
}

// handleEvents streams "overview" events for every page and, with ?app=NAME, "log" events with the
// deploy log of that app.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	ch, snap, ok := s.live.subscribe(s.overviewJSON)
	if !ok {
		http.Error(w, "Muitas abas abertas. Feche algumas e recarregue.", http.StatusTooManyRequests)
		return
	}
	defer s.live.unsubscribe(ch)

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // the server-wide 30 s would cut the stream
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, data []byte) bool {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if snap != nil && !send("overview", snap) {
		return
	}
	if !send("ready", []byte("{}")) {
		return
	}

	var tail *logTail
	name := r.URL.Query().Get("app")
	if a, found := s.store.Get(name); found && name != "" {
		tail = &logTail{path: s.dep.Paths.LogFile(a.Name)}
		if st, err := os.Stat(tail.path); err == nil && !a.Deploying() {
			tail.off = st.Size() // nothing running: only what comes next is news
			// Record the first line too, so a deploy that starts and outgrows this size before the
			// first tick is still seen as a new log.
			_, _ = tail.read()
		}
	}
	lastStatus := ""

	logTick := time.NewTicker(liveLogEvery)
	defer logTick.Stop()
	beat := time.NewTicker(liveHeartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case b := <-ch:
			if !send("overview", b) {
				return
			}
		case <-beat.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-logTick.C:
			if tail == nil {
				continue
			}
			a, found := s.store.Get(name)
			if !found {
				return // the app was deleted
			}
			text, reset := tail.read()
			if text == "" && !reset && a.Status == lastStatus {
				continue
			}
			lastStatus = a.Status
			b, _ := json.Marshal(logEvent{Text: text, Deploying: a.Deploying(), Status: a.Status, Reset: reset})
			if !send("log", b) {
				return
			}
		}
	}
}
