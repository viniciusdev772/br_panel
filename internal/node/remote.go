package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// Remote is a server reached through its agent. Dial opens one stream of the tunnel; the agent
// answers with the same Local the panel uses for itself, so Remote adds transport and nothing else.
type Remote struct {
	name string
	hc   *http.Client
}

// NewRemote returns the Node for the server called name, reached by dial.
func NewRemote(name string, dial func(ctx context.Context) (net.Conn, error)) *Remote {
	tr := &http.Transport{
		DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     time.Minute,
	}
	return &Remote{name: name, hc: &http.Client{Transport: tr}}
}

// Name implements Node.
func (r *Remote) Name() string { return r.name }

// call posts in to path on the agent and decodes the answer into out.
func (r *Remote) call(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w (%s): %v", ErrUnreachable, r.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("servidor %s recusou: %s", r.name, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out)
}

// quick bounds calls whose Node method has no context.
func quick() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func replyErr(rep Reply) error {
	switch {
	case rep.NotExist:
		return fs.ErrNotExist
	case rep.Err != "":
		return errors.New(rep.Err)
	}
	return nil
}

// Systemctl implements Node.
func (r *Remote) Systemctl(ctx context.Context, log io.Writer, args ...string) error {
	fmt.Fprintf(log, "$ systemctl %s   (servidor %s)\n", strings.Join(args, " "), r.name)
	var rep Reply
	if err := r.call(ctx, PathSystemctl, Args{Args: args}, &rep); err != nil {
		return err
	}
	_, _ = io.WriteString(log, rep.Out)
	return replyErr(rep)
}

// Ctl implements Node.
func (r *Remote) Ctl(args ...string) (string, error) {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if err := r.call(ctx, PathCtl, Args{Args: args}, &rep); err != nil {
		return err.Error(), err
	}
	return rep.Out, replyErr(rep)
}

// UnitsState implements Node: an unreachable server is "unknown", never "inactive".
func (r *Remote) UnitsState(units []string) string {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if r.call(ctx, PathState, Units{Units: units}, &rep) != nil {
		return "unknown"
	}
	return rep.Out
}

// UnitsInfo implements Node.
func (r *Remote) UnitsInfo(units []string) systemd.ServiceInfo {
	ctx, cancel := quick()
	defer cancel()
	var rep InfoReply
	_ = r.call(ctx, PathInfo, Units{Units: units}, &rep)
	return rep.Info
}

// Journal implements Node.
func (r *Remote) Journal(units []string, lines int) string {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if err := r.call(ctx, PathJournal, Units{Units: units, Lines: lines}, &rep); err != nil {
		return "Sem contato com o servidor " + r.name + ": os logs aparecem quando ele voltar.\n"
	}
	return rep.Out
}

// WriteFile implements Node.
func (r *Remote) WriteFile(path string, data []byte, perm fs.FileMode) error {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if err := r.call(ctx, PathWrite, File{Path: path, Data: data, Perm: uint32(perm.Perm())}, &rep); err != nil {
		return err
	}
	return replyErr(rep)
}

// Remove implements Node.
func (r *Remote) Remove(path string) error {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if err := r.call(ctx, PathRemove, File{Path: path}, &rep); err != nil {
		return err
	}
	return replyErr(rep)
}

// Exists implements Node.
func (r *Remote) Exists(path string) bool {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	return r.call(ctx, PathExists, File{Path: path}, &rep) == nil && rep.OK
}

// Listening implements Node.
func (r *Remote) Listening(ctx context.Context, port int, timeout time.Duration) bool {
	var rep Reply
	return r.call(ctx, PathListening, Port{Port: port, TimeoutMS: timeout.Milliseconds()}, &rep) == nil && rep.OK
}

// Host implements Node.
func (r *Remote) Host(dataDir string) sysinfo.HostStats {
	ctx, cancel := quick()
	defer cancel()
	var h sysinfo.HostStats
	_ = r.call(ctx, PathHost, HostReq{DataDir: dataDir}, &h)
	return h
}

// Hello asks the agent who it is; it doubles as the heartbeat.
func (r *Remote) Hello(ctx context.Context) (Hello, error) {
	var h Hello
	err := r.call(ctx, PathHello, struct{}{}, &h)
	return h, err
}

// Close drops idle streams (the tunnel itself belongs to whoever dials).
func (r *Remote) Close() { r.hc.CloseIdleConnections() }
