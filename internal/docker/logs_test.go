package docker_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func frame(buf *bytes.Buffer, stream byte, payload string) {
	var h [8]byte
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	buf.Write(h[:])
	buf.WriteString(payload)
}

func read(t *testing.T, b []byte, ct string, ts bool) []docker.LogLine {
	t.Helper()
	var out []docker.LogLine
	if err := docker.ReadLogs(bytes.NewReader(b), ct, ts, func(l docker.LogLine) { out = append(out, l) }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReadLogsDemuxAndReassembly(t *testing.T) {
	const mux = "application/vnd.docker.multiplexed-stream"
	t.Run("plain frames, both streams", func(t *testing.T) {
		var b bytes.Buffer
		frame(&b, 1, "hello\n")
		frame(&b, 2, "bad thing\n")
		frame(&b, 1, "world\n")
		got := read(t, b.Bytes(), mux, false)
		want := []docker.LogLine{{Stream: "stdout", Text: "hello"}, {Stream: "stderr", Text: "bad thing"}, {Stream: "stdout", Text: "world"}}
		if len(got) != 3 {
			t.Fatalf("got %+v", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("line %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	})
	t.Run("a long line split over frames of one stream, interleaved with the other", func(t *testing.T) {
		// The local/json drivers split long lines into messages, each with its own timestamp, and
		// stdout/stderr frames can be interleaved between the pieces.
		var b bytes.Buffer
		frame(&b, 1, "2026-12-02T10:00:00.000000001Z AAAA")
		frame(&b, 2, "2026-12-02T10:00:00.000000002Z err one\n")
		frame(&b, 1, "2026-12-02T10:00:00.000000003Z BBBB")
		frame(&b, 1, "2026-12-02T10:00:00.000000004Z CC\n")
		frame(&b, 1, "2026-12-02T10:00:01.000000000Z next\n")
		got := read(t, b.Bytes(), mux, true)
		if len(got) != 3 {
			t.Fatalf("got %+v", got)
		}
		// stderr line completes first (arrival order), the stdout line keeps its FIRST timestamp
		if got[0].Text != "err one" || got[0].Stream != "stderr" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Text != "AAAABBBBCC" || got[1].Stream != "stdout" || got[1].Time.Nanosecond() != 1 {
			t.Fatalf("got[1] = %+v", got[1])
		}
		if got[2].Text != "next" || got[2].Time.Second() != 1 {
			t.Fatalf("got[2] = %+v", got[2])
		}
	})
	t.Run("several lines in one frame, CRLF, last line without newline", func(t *testing.T) {
		var b bytes.Buffer
		frame(&b, 1, "a\r\nb\nc")
		got := read(t, b.Bytes(), mux, false)
		if len(got) != 3 || got[0].Text != "a" || got[1].Text != "b" || got[2].Text != "c" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("cut inside a frame flushes the partial line", func(t *testing.T) {
		var b bytes.Buffer
		frame(&b, 1, "one\n")
		frame(&b, 1, "two-and-more")
		cut := b.Bytes()[:b.Len()-5]
		got := read(t, cut, mux, false)
		if len(got) != 2 || got[0].Text != "one" || got[1].Text != "two-and" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("raw TTY stream (no framing)", func(t *testing.T) {
		got := read(t, []byte("2026-12-02T10:00:00Z tty line\nsecond\n"), "application/vnd.docker.raw-stream", true)
		if len(got) != 2 || got[0].Text != "tty line" || got[0].Time.IsZero() || got[1].Text != "second" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("old daemons label framed streams raw-stream", func(t *testing.T) {
		var b bytes.Buffer
		frame(&b, 1, "framed\n")
		got := read(t, b.Bytes(), "application/vnd.docker.raw-stream", false)
		if len(got) != 1 || got[0].Text != "framed" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		if got := read(t, nil, mux, true); len(got) != 0 {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestMergeLogsAndFormat(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	a := []docker.LogLine{{Time: t0.Add(1 * time.Second), Text: "a1"}, {Time: t0.Add(3 * time.Second), Text: "a2"}}
	b := []docker.LogLine{{Time: t0.Add(2 * time.Second), Text: "b1"}, {Time: t0.Add(4 * time.Second), Text: "b2"}}
	var texts []string
	for _, l := range docker.MergeLogs(a, b) {
		texts = append(texts, l.Text)
	}
	if strings.Join(texts, " ") != "a1 b1 a2 b2" {
		t.Fatalf("merged = %v", texts)
	}
	// without timestamps the arrival order is kept
	m := docker.MergeLogs([]docker.LogLine{{Text: "x"}}, []docker.LogLine{{Text: "y"}})
	if m[0].Text != "x" || m[1].Text != "y" {
		t.Fatalf("merged = %+v", m)
	}
	if got := a[0].Format(); got != "2026-12-02T10:00:01Z a1" {
		t.Fatalf("Format = %q", got)
	}
	if got := (docker.LogLine{Text: "plain"}).Format(); got != "plain" {
		t.Fatalf("Format = %q", got)
	}
}

// The fake splits a long line into 16 KiB messages like Docker's local driver; Logs must put it back.
func TestLogsReassemblesLongLineFromDaemon(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	long := strings.Repeat("x", 40000)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "longlog", Image: "app:1",
		Cmd: []string{"sh", "-c", "echo " + long + "; echo tail; sleep 9"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []bool{true, false} {
		lines, err := dk.Logs(ctx, c.ID, docker.LogOpts{Timestamps: ts})
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) != 2 || lines[0].Text != long || lines[1].Text != "tail" {
			t.Fatalf("timestamps=%v: %d lines, first has %d bytes", ts, len(lines), len(lines[0].Text))
		}
		if ts && lines[0].Time.IsZero() {
			t.Fatal("missing timestamp on the reassembled line")
		}
	}
}

func TestFollowLogsStopsWithContext(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	c, _ := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "follow", Image: "app:1", Cmd: []string{"sh", "-c", "echo first; sleep 30"}})
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	fctx, cancel := context.WithCancel(ctx)
	got := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- dk.FollowLogs(fctx, c.ID, docker.LogOpts{}, func(l docker.LogLine) { got <- l.Text })
	}()
	select {
	case s := <-got:
		if s != "first" {
			t.Fatalf("line = %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no line followed")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FollowLogs after cancel = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FollowLogs did not stop")
	}
}

// A container that never ends its line must not make the reader keep everything it ever wrote.
func TestReadLogsBoundsALineWithoutNewline(t *testing.T) {
	var b bytes.Buffer
	piece := strings.Repeat("x", 16<<10)
	for range 200 { // 3.2 MiB and no newline
		frame(&b, 1, piece)
	}
	frame(&b, 1, "fim\n")
	longest, total := 0, 0
	err := docker.ReadLogs(bytes.NewReader(b.Bytes()), "application/vnd.docker.multiplexed-stream", false, func(l docker.LogLine) {
		longest = max(longest, len(l.Text))
		total += len(l.Text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if longest > (1<<20)+(16<<10) {
		t.Errorf("uma linha de %d bytes foi guardada inteira", longest)
	}
	if total != 200*len(piece)+len("fim") {
		t.Errorf("perdeu bytes: %d", total)
	}
}
