package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LogOpts selects what Logs returns.
type LogOpts struct {
	// Tail is the number of last lines (0 = all).
	Tail int
	// Since limits to lines newer than this time (zero = no limit).
	Since time.Time
	// Timestamps asks the daemon for an RFC 3339 prefix on every line; LogLine.Time is filled
	// from it. Always set it when lines of several containers must be merged.
	Timestamps bool
}

// LogLine is one reassembled log line.
type LogLine struct {
	Time   time.Time // zero without Timestamps
	Stream string    // "stdout" or "stderr"
	Text   string    // without the trailing newline
}

func (o LogOpts) query(follow bool) url.Values {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}}
	if o.Tail > 0 {
		q.Set("tail", strconv.Itoa(o.Tail))
	} else {
		q.Set("tail", "all")
	}
	if !o.Since.IsZero() {
		q.Set("since", strconv.FormatInt(o.Since.Unix(), 10))
	}
	if o.Timestamps {
		q.Set("timestamps", "1")
	}
	if follow {
		q.Set("follow", "1")
	}
	return q
}

// Logs returns the last lines of a container's logs, demultiplexed and reassembled (see
// ReadLogs). The container may be stopped.
func (c *Client) Logs(ctx context.Context, id string, o LogOpts) ([]LogLine, error) {
	p, err := containerPath(id, "/logs")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := c.stream(ctx, request{method: http.MethodGet, path: p, query: o.query(false)})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var lines []LogLine
	err = ReadLogs(resp.Body, resp.Header.Get("Content-Type"), o.Timestamps, func(l LogLine) { lines = append(lines, l) })
	return lines, err
}

// FollowLogs streams new lines to fn until ctx ends (nil error) or the container's log closes.
func (c *Client) FollowLogs(ctx context.Context, id string, o LogOpts, fn func(LogLine)) error {
	p, err := containerPath(id, "/logs")
	if err != nil {
		return err
	}
	resp, err := c.stream(ctx, request{method: http.MethodGet, path: p, query: o.query(true)})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	err = ReadLogs(resp.Body, resp.Header.Get("Content-Type"), o.Timestamps, fn)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// maxFrame bounds one frame: the header size is untrusted input from the socket.
const maxFrame = 16 << 20

// maxLogLine bounds one line joined from several frames; a longer one is delivered in pieces.
const maxLogLine = 1 << 20

// ReadLogs decodes the body of a logs call. Without a TTY the body is a multiplexed stream of
// frames (8-byte header: stream, 3 zero bytes, big-endian size). The daemon writes one frame per
// log message and the `local`/json drivers split long lines into several messages, each with its
// own timestamp, so a frame is NOT a line: pieces are joined per stream until the newline, and
// the timestamp of the continuation pieces is dropped. A TTY container sends the raw bytes.
func ReadLogs(r io.Reader, contentType string, timestamps bool, emit func(LogLine)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	if !strings.Contains(contentType, "multiplexed") {
		// Older daemons label both kinds "raw-stream": recognise a frame header by its shape.
		hdr, _ := br.Peek(8)
		if !looksFramed(hdr) {
			return readRawLines(br, timestamps, emit)
		}
	}
	type pending struct {
		buf  []byte
		ts   time.Time
		open bool // the previous frame ended mid-line
	}
	var st [3]pending // index = stream id (1 stdout, 2 stderr; 0 stdin unused)
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			return err
		}
		stream := hdr[0]
		size := binary.BigEndian.Uint32(hdr[4:])
		if size > maxFrame {
			return fmt.Errorf("docker: quadro de log de %d bytes é grande demais", size)
		}
		payload := make([]byte, size)
		n, rerr := io.ReadFull(br, payload)
		truncated := rerr != nil
		if truncated && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return rerr
		}
		payload = payload[:n] // a stream cut inside a frame (container removed): keep what arrived
		p := &st[clampStream(stream)]
		data := payload
		var ts time.Time
		if timestamps {
			t, rest := splitTimestamp(data)
			if !p.open {
				ts = t
			}
			data = rest
		}
		if !p.open {
			p.ts = ts
		}
		p.buf = append(p.buf, data...)
		for {
			i := bytes.IndexByte(p.buf, '\n')
			if i < 0 {
				break
			}
			emit(LogLine{Time: p.ts, Stream: streamName(stream), Text: strings.TrimSuffix(string(p.buf[:i]), "\r")})
			p.buf = p.buf[i+1:]
			// A message that carried several lines: later lines share the timestamp.
		}
		if len(p.buf) > maxLogLine {
			// A container that never writes a newline (the app is untrusted code) would otherwise
			// grow this buffer for as long as the logs are followed: the line is cut here.
			emit(LogLine{Time: p.ts, Stream: streamName(stream), Text: string(p.buf)})
			p.buf = nil
		}
		p.open = len(p.buf) > 0
		if truncated {
			break
		}
	}
	for i := range st {
		if len(st[i].buf) > 0 {
			emit(LogLine{Time: st[i].ts, Stream: streamName(byte(i)), Text: string(st[i].buf)})
		}
	}
	return nil
}

func clampStream(s byte) int {
	if s > 2 {
		return 0
	}
	return int(s)
}

func streamName(s byte) string {
	if s == 2 {
		return "stderr"
	}
	return "stdout"
}

func looksFramed(h []byte) bool {
	return len(h) == 8 && h[0] <= 2 && h[1] == 0 && h[2] == 0 && h[3] == 0
}

func readRawLines(br *bufio.Reader, timestamps bool, emit func(LogLine)) error {
	sc := bufio.NewScanner(br)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		b := sc.Bytes()
		var ts time.Time
		if timestamps {
			ts, b = splitTimestamp(b)
		}
		emit(LogLine{Time: ts, Stream: "stdout", Text: strings.TrimSuffix(string(b), "\r")})
	}
	return sc.Err()
}

// splitTimestamp separates the "2006-01-02T15:04:05.999999999Z " prefix of a line.
func splitTimestamp(b []byte) (time.Time, []byte) {
	i := bytes.IndexByte(b, ' ')
	if i <= 0 || i > 40 {
		return time.Time{}, b
	}
	t, err := time.Parse(time.RFC3339Nano, string(b[:i]))
	if err != nil {
		return time.Time{}, b
	}
	return t, b[i+1:]
}

// MergeLogs combines the lines of several containers ordered by timestamp (stable for equal
// times, lines without a timestamp keep their place), prefixing nothing: callers add "[k]".
func MergeLogs(sets ...[]LogLine) []LogLine {
	var all []LogLine
	for _, s := range sets {
		all = append(all, s...)
	}
	for _, l := range all {
		if l.Time.IsZero() {
			return all // no usable order: keep the arrival order
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Time.Before(all[j].Time) })
	return all
}

// Format renders a line like the journal viewer expects: "2026-12-02T10:00:00Z message".
func (l LogLine) Format() string {
	if l.Time.IsZero() {
		return l.Text
	}
	return fmt.Sprintf("%s %s", l.Time.UTC().Format(time.RFC3339), l.Text)
}
