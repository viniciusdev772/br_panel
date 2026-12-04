package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ExecSpec describes one command to run inside a running container.
type ExecSpec struct {
	// Cmd is the argv. Run a shell explicitly ({"sh","-c",script}) when one is wanted: distroless
	// and scratch images have none.
	Cmd []string
	// Env adds variables to the process (secrets go here, never in Cmd).
	Env        []string
	User       string
	WorkingDir string
	// Stdin, when set, is copied to the process (the connection is hijacked); nil means no input.
	Stdin io.Reader
}

// ExecResult is how the command ended.
type ExecResult struct {
	ExitCode int
	// Pid is the host PID of the process, 0 when it was not seen.
	Pid int
}

// ExecState is GET /exec/{id}/json.
type ExecState struct {
	Running  bool `json:"Running"`
	ExitCode *int `json:"ExitCode"` // null while running
	Pid      int  `json:"Pid"`
}

// ExecInspect returns the state of an exec instance.
func (c *Client) ExecInspect(ctx context.Context, execID string) (ExecState, error) {
	p, err := segPath("exec", "/exec/", execID, "/json")
	if err != nil {
		return ExecState{}, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	var st ExecState
	err = c.do(ctx, request{method: http.MethodGet, path: p}, &st)
	return st, err
}

// Exec runs spec in the container and copies the demultiplexed output to stdout and stderr (nil
// discards). It returns after the process ended and its exit code is known: the code is null in
// the API while the process still runs, so it polls until Running is false. There is no time
// limit of its own, even when the command closes stdout and stderr and keeps running: put a
// deadline on ctx.
//
// When ctx ends before the command does, Exec kills the process through its host PID (and its
// children): cancelling the HTTP request alone leaves the process running inside the container.
// It does not rely on `timeout` existing in the image. A daemon on another server (NewWithDialer)
// is out of reach of that kill: there the process is left running.
func (c *Client) Exec(ctx context.Context, id string, spec ExecSpec, stdout, stderr io.Writer) (ExecResult, error) {
	if len(spec.Cmd) == 0 {
		return ExecResult{}, errors.New("docker: exec sem comando")
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	body := map[string]any{
		"AttachStdout": true, "AttachStderr": true, "AttachStdin": spec.Stdin != nil,
		"Tty": false, "Cmd": spec.Cmd,
	}
	if len(spec.Env) > 0 {
		body["Env"] = spec.Env
	}
	if spec.User != "" {
		body["User"] = spec.User
	}
	if spec.WorkingDir != "" {
		body["WorkingDir"] = spec.WorkingDir
	}
	cpath, err := containerPath(id, "/exec")
	if err != nil {
		return ExecResult{}, err
	}
	var created struct {
		ID string `json:"Id"`
	}
	cctx, cancel := short(ctx)
	err = c.do(cctx, request{method: http.MethodPost, path: cpath, body: body}, &created)
	cancel()
	if err != nil {
		return ExecResult{}, err
	}
	startPath, err := segPath("exec", "/exec/", created.ID, "/start")
	if err != nil {
		return ExecResult{}, err
	}

	var streamErr error
	if spec.Stdin != nil {
		streamErr = c.execHijack(ctx, created.ID, spec.Stdin, stdout, stderr)
	} else {
		var resp *http.Response
		resp, streamErr = c.stream(ctx, request{method: http.MethodPost, path: startPath, body: map[string]any{"Detach": false, "Tty": false}})
		if streamErr == nil {
			streamErr = demux(resp.Body, stdout, stderr)
			resp.Body.Close()
		}
	}
	if ctx.Err() != nil {
		res := ExecResult{}
		res.Pid = c.killExec(created.ID)
		return res, ctx.Err()
	}
	if streamErr != nil {
		c.killExec(created.ID)
		return ExecResult{}, streamErr
	}

	// Poll for the exit code until ctx ends: a command may close its output and keep running
	// (a daemonizing script), and only the caller knows how long that may take.
	for delay := 10 * time.Millisecond; ; delay = min(delay*2, 200*time.Millisecond) {
		st, err := c.ExecInspect(ctx, created.ID)
		if err != nil {
			if ctx.Err() != nil {
				c.killExec(created.ID)
			}
			return ExecResult{}, err
		}
		if !st.Running && st.ExitCode != nil {
			return ExecResult{ExitCode: *st.ExitCode, Pid: st.Pid}, nil
		}
		select {
		case <-ctx.Done():
			res := ExecResult{Pid: c.killExec(created.ID)}
			return res, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// killExec kills a still-running exec process tree by host PID, with a context of its own (the
// caller's is usually already cancelled). It returns the PID it saw (0 when none).
func (c *Client) killExec(execID string) int {
	if c.dial != nil {
		// The PID of a daemon on another server is a PID of that machine: killing it here would hit
		// an unrelated process of the panel's own server, one that the other server got to choose.
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var pid int
	for range 20 { // the PID appears a moment after start
		st, err := c.ExecInspect(ctx, execID)
		if err != nil {
			return 0
		}
		if !st.Running {
			return st.Pid
		}
		if st.Pid > 0 {
			pid = st.Pid
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid > 0 {
		KillTree("/proc", pid)
	}
	return pid
}

// KillTree sends SIGKILL to pid and all of its descendants (found through <procRoot>/*/stat
// parent links), repeating once to catch children forked in between. The root panel can kill any
// container process by its host PID.
func KillTree(procRoot string, pid int) {
	if pid <= 1 {
		return
	}
	for range 2 {
		tree := descendants(procRoot, pid)
		for _, p := range tree {
			_ = syscall.Kill(p, syscall.SIGKILL) // best effort: it may have exited already
		}
	}
}

func descendants(procRoot string, root int) []int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return []int{root}
	}
	children := map[int][]int{}
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parentheses, so cut at the last ")".
		s := string(b)
		i := strings.LastIndex(s, ")")
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 2 {
			continue
		}
		pp, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		children[pp] = append(children[pp], n)
	}
	out := []int{root}
	for i := 0; i < len(out); i++ {
		out = append(out, children[out[i]]...)
	}
	return out
}

// demux copies a multiplexed stream (8-byte header per frame) into the two writers.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	br := bufio.NewReaderSize(r, 32<<10)
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		w := stdout
		if hdr[0] == 2 {
			w = stderr
		}
		if hdr[0] == 0 { // stdin echo, never expected
			w = io.Discard
		}
		if _, err := io.CopyN(w, br, n); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// execHijack starts an exec with stdin: the daemon switches the connection to a raw duplex
// stream (HTTP 101), which net/http cannot express, so the request is written by hand.
func (c *Client) execHijack(ctx context.Context, execID string, stdin io.Reader, stdout, stderr io.Writer) error {
	api, err := c.ensureAPI(ctx)
	if err != nil {
		return err
	}
	conn, err := c.connect(ctx)
	if err != nil {
		return c.transportErr(err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	payload, _ := json.Marshal(map[string]any{"Detach": false, "Tty": false})
	epath, err := segPath("exec", "/exec/", execID, "/start")
	if err != nil {
		return err
	}
	path := c.prefix + "/v" + api + epath
	c.logReq(http.MethodPost, path)
	var req bytes.Buffer
	fmt.Fprintf(&req, "POST %s HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n", path, len(payload))
	req.Write(payload)
	if _, err := conn.Write(req.Bytes()); err != nil {
		return err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return decodeError(resp, request{method: http.MethodPost, path: path})
	}

	// Not waited for: a reader blocked on stdin cannot be interrupted, and must not hang Exec.
	go func() {
		_, _ = io.Copy(conn, stdin) // a broken pipe here just means the process stopped reading
		if uc, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = uc.CloseWrite() // EOF on the process's stdin
		}
	}()
	err = demux(br, stdout, stderr)
	conn.Close()
	return err
}
