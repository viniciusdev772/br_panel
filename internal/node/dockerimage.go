package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const localDockerSocket = "/var/run/docker.sock"

// DockerImages is implemented by a Node that can stream brpanel/<app>:rN image tarballs out of
// and into its Docker daemon (docs/adr/0011). It is a separate interface so fakes of Node and
// DockerCLI keep compiling.
type DockerImages interface {
	DockerImageExport(ctx context.Context, ref string) (io.ReadCloser, error)
	DockerImageImport(ctx context.Context, ref string, tarStream io.Reader) error
}

// DockerImageExport implements DockerImages by streaming the image tarball from the agent.
// Closing or reading to EOF validates the trailing ExecErrTrailer so a cut stream is an error.
func (r *Remote) DockerImageExport(ctx context.Context, ref string) (io.ReadCloser, error) {
	body, err := json.Marshal(DockerImageExportReq{Ref: ref})
	if err != nil {
		return nil, err
	}
	resp, err := r.post(ctx, PathDockerImageExport, bytes.NewReader(body), "application/json")
	if err != nil {
		return nil, err
	}
	return &trailerReadCloser{
		ctx:  ctx,
		name: r.name,
		resp: resp,
	}, nil
}

// DockerImageImport implements DockerImages by streaming tarStream directly into the agent's
// typed import route (chunked transfer, never buffered in memory).
func (r *Remote) DockerImageImport(ctx context.Context, ref string, tarStream io.Reader) error {
	if tarStream == nil {
		return errors.New("stream da imagem vazio")
	}
	q := url.Values{"ref": {ref}}
	resp, err := r.post(ctx, PathDockerImageImport+"?"+q.Encode(), tarStream, "application/x-tar")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var rep Reply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rep); err != nil {
		return fmt.Errorf("%w (%s): sem resposta do agente: %v", ErrUnreachable, r.name, err)
	}
	return replyErr(rep)
}

// trailerReadCloser wraps a streaming HTTP response body and checks ExecErrTrailer upon EOF.
type trailerReadCloser struct {
	ctx  context.Context
	name string
	resp *http.Response
	done bool
}

func (t *trailerReadCloser) Read(p []byte) (int, error) {
	n, err := t.resp.Body.Read(p)
	if err == io.EOF && !t.done {
		t.done = true
		switch msg := t.resp.Trailer.Get(ExecErrTrailer); msg {
		case ExecOK:
			return n, io.EOF
		case "":
			return n, fmt.Errorf("%w (%s): o envio da imagem terminou sem resposta do agente", ErrUnreachable, t.name)
		default:
			return n, errors.New(msg)
		}
	}
	if err != nil && err != io.EOF {
		if t.ctx.Err() != nil {
			return n, t.ctx.Err()
		}
		return n, fmt.Errorf("%w (%s): a conexão caiu durante o envio da imagem: %v", ErrUnreachable, t.name, err)
	}
	return n, err
}

func (t *trailerReadCloser) Close() error { return t.resp.Body.Close() }

func localDockerClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", localDockerSocket)
		},
		DisableCompression: true,
	}}
}

// DockerImageExport implements DockerImages on this machine against the default Docker socket.
// Callers that have a configured docker.Client (such as deploy) should use it directly to respect
// custom docker_socket settings.
func (Local) DockerImageExport(ctx context.Context, ref string) (io.ReadCloser, error) {
	if ref == "" || strings.ContainsAny(ref, " \t\r\n?&#") || strings.Contains(ref, "..") {
		return nil, fmt.Errorf("referência de imagem inválida: %q", ref)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/images/"+ref+"/get", nil)
	if err != nil {
		return nil, err
	}
	resp, err := localDockerClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker export local: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("docker export local (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp.Body, nil
}

// DockerImageImport implements DockerImages on this machine against the default Docker socket.
func (Local) DockerImageImport(ctx context.Context, _ string, tarStream io.Reader) error {
	if tarStream == nil {
		return errors.New("stream da imagem vazio")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/images/load?quiet=1", tarStream)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := localDockerClient().Do(req)
	if err != nil {
		return fmt.Errorf("docker import local: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("docker import local (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l struct {
			Error       string                    `json:"error"`
			ErrorDetail *struct{ Message string } `json:"errorDetail"`
		}
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return fmt.Errorf("docker import local: resposta inválida: %w", err)
		}
		if l.Error != "" || (l.ErrorDetail != nil && l.ErrorDetail.Message != "") {
			msg := l.Error
			if l.ErrorDetail != nil && l.ErrorDetail.Message != "" {
				msg = l.ErrorDetail.Message
			}
			return fmt.Errorf("docker import local: %s", msg)
		}
	}
	return sc.Err()
}
