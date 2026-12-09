package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// PullError is an in-band failure of a pull: the daemon answers HTTP 200 and reports the error
// as a JSON line in the progress stream.
type PullError struct {
	Ref     string
	Message string
}

func (e *PullError) Error() string {
	return fmt.Sprintf("docker: falha ao baixar %s: %s", e.Ref, e.Message)
}

// IsRateLimited reports whether an error is Docker Hub's pull rate limit (429 /
// "toomanyrequests"); the caller shows the registry/mirror hint.
func IsRateLimited(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "toomanyrequests") || strings.Contains(m, "rate limit") || apiStatus(err) == http.StatusTooManyRequests
}

// pullLine is one JSON line of the progress stream.
type pullLine struct {
	Status         string                    `json:"status"`
	ID             string                    `json:"id"`
	Error          string                    `json:"error"`
	ErrorDetail    *struct{ Message string } `json:"errorDetail"`
	ProgressDetail struct {
		Current int64 `json:"current"`
		Total   int64 `json:"total"`
	} `json:"progressDetail"`
}

// PullImage downloads ref. auth may be nil (anonymous). Progress is condensed into the log: one
// line per finished layer plus the final status and a summary at most every 5 seconds. In-band
// errors become a *PullError.
func (c *Client) PullImage(ctx context.Context, ref string, auth *Auth, log io.Writer) error {
	r, err := ParseRef(ref)
	if err != nil {
		return err
	}
	if log == nil {
		log = io.Discard
	}
	q := url.Values{}
	// fromImage carries no tag; a digest reference goes in fromImage as repo@sha256:... with no
	// tag parameter. With neither, "latest" is explicit so the daemon does not pull every tag.
	from := r.Host + "/" + r.Repo
	switch {
	case r.Digest != "":
		q.Set("fromImage", from+"@"+r.Digest)
	case r.Tag != "":
		q.Set("fromImage", from)
		q.Set("tag", r.Tag)
	default:
		q.Set("fromImage", from)
		q.Set("tag", "latest")
	}
	hdr := http.Header{}
	if auth != nil {
		if h := auth.Header(); h != "" {
			hdr.Set("X-Registry-Auth", h)
		}
	}
	fmt.Fprintf(log, "Baixando a imagem %s\n", ref)
	resp, err := c.stream(ctx, request{method: http.MethodPost, path: "/images/create", query: q, header: hdr})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	layers, done := map[string]bool{}, 0
	last := time.Now()
	for sc.Scan() {
		var l pullLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Error != "" || l.ErrorDetail != nil {
			msg := l.Error
			if l.ErrorDetail != nil && l.ErrorDetail.Message != "" {
				msg = l.ErrorDetail.Message
			}
			return &PullError{Ref: ref, Message: msg}
		}
		if l.ID != "" {
			layers[l.ID] = true
		}
		switch {
		case l.ID != "" && (l.Status == "Pull complete" || l.Status == "Already exists"):
			done++
			fmt.Fprintf(log, "  camada %s: %s\n", l.ID, l.Status)
		case l.ID == "" && l.Status != "":
			fmt.Fprintf(log, "%s\n", l.Status)
		}
		if time.Since(last) >= 5*time.Second {
			last = time.Now()
			fmt.Fprintf(log, "  baixando: %d de %d camadas prontas\n", done, len(layers))
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

// ImageConfig is the part of an image's Config the panel reads.
type ImageConfig struct {
	User         string              `json:"User"`
	Cmd          []string            `json:"Cmd"`
	Entrypoint   []string            `json:"Entrypoint"`
	WorkingDir   string              `json:"WorkingDir"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	Volumes      map[string]struct{} `json:"Volumes"`
	Labels       map[string]string   `json:"Labels"`
	Healthcheck  *struct {
		Test []string `json:"Test"`
	} `json:"Healthcheck"`
}

// HasHealthcheck is true when the image declares a HEALTHCHECK (and not `NONE`).
func (c ImageConfig) HasHealthcheck() bool {
	return c.Healthcheck != nil && len(c.Healthcheck.Test) > 0 && c.Healthcheck.Test[0] != "NONE"
}

// FirstTCPPort returns the lowest exposed TCP port (0 when none).
func (c ImageConfig) FirstTCPPort() int {
	best := 0
	for k := range c.ExposedPorts {
		var p int
		var proto string
		if _, err := fmt.Sscanf(strings.Replace(k, "/", " ", 1), "%d %s", &p, &proto); err != nil || (proto != "" && proto != "tcp") {
			continue
		}
		if best == 0 || p < best {
			best = p
		}
	}
	return best
}

// ImageInfo is GET /images/{name}/json.
type ImageInfo struct {
	// ID is the image ID: with the containerd snapshotter it is a manifest digest, and locally
	// built images have no RepoDigests, so record this, not a digest, for built images.
	ID           string      `json:"Id"`
	RepoTags     []string    `json:"RepoTags"`
	RepoDigests  []string    `json:"RepoDigests"`
	Architecture string      `json:"Architecture"`
	OS           string      `json:"Os"`
	Size         int64       `json:"Size"`
	Created      string      `json:"Created"`
	Config       ImageConfig `json:"Config"`
}

// ImageMeta returns the ID and CPU architecture of an image already present in the daemon.
func (c *Client) ImageMeta(ctx context.Context, name string) (id, arch string, err error) {
	info, err := c.InspectImage(ctx, name)
	if err != nil {
		return "", "", err
	}
	return info.ID, info.Architecture, nil
}

// ExportImage streams an image tarball from GET /images/{name}/get (equivalent to `docker save`).
// The caller must close the returned reader.
func (c *Client) ExportImage(ctx context.Context, name string) (io.ReadCloser, error) {
	p, err := imagePath(name, "/get")
	if err != nil {
		return nil, err
	}
	resp, err := c.stream(ctx, request{method: http.MethodGet, path: p})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// loadLine is one JSON line answered by POST /images/load.
type loadLine struct {
	Stream      string                    `json:"stream"`
	Error       string                    `json:"error"`
	ErrorDetail *struct{ Message string } `json:"errorDetail"`
}

// ImportImage streams a tarball into POST /images/load (equivalent to `docker load`) and validates
// the JSON-lines answer from the daemon: any in-band daemon error becomes a Go error.
func (c *Client) ImportImage(ctx context.Context, r io.Reader) error {
	if r == nil {
		return fmt.Errorf("docker: stream da imagem vazio")
	}
	hdr := http.Header{"Content-Type": {"application/x-tar"}}
	resp, err := c.stream(ctx, request{
		method: http.MethodPost,
		path:   "/images/load",
		query:  url.Values{"quiet": {"1"}},
		raw:    r,
		header: hdr,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l loadLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return fmt.Errorf("docker: resposta inválida de /images/load: %w", err)
		}
		if l.Error != "" || (l.ErrorDetail != nil && l.ErrorDetail.Message != "") {
			msg := l.Error
			if l.ErrorDetail != nil && l.ErrorDetail.Message != "" {
				msg = l.ErrorDetail.Message
			}
			return fmt.Errorf("docker: falha ao importar imagem: %s", msg)
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("docker: lendo resposta de /images/load: %w", err)
	}
	return nil
}

// InspectImage returns an image by tag or ID; IsNotFound when absent.
func (c *Client) InspectImage(ctx context.Context, name string) (ImageInfo, error) {
	p, err := imagePath(name, "/json")
	if err != nil {
		return ImageInfo{}, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	var v ImageInfo
	err = c.do(ctx, request{method: http.MethodGet, path: p}, &v)
	return v, err
}

// ImageExists reports whether the image is present locally. Other errors are returned.
func (c *Client) ImageExists(ctx context.Context, name string) (bool, error) {
	if _, err := c.InspectImage(ctx, name); err != nil {
		if IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ImageSummary is one row of GET /images/json.
type ImageSummary struct {
	ID          string   `json:"Id"`
	RepoTags    []string `json:"RepoTags"`
	RepoDigests []string `json:"RepoDigests"`
	Created     int64    `json:"Created"`
	Size        int64    `json:"Size"`
	// Containers is -1 in this listing (the daemon only counts them for /system/df): use
	// Client.ImagesInUse.
	Containers int               `json:"Containers"`
	Labels     map[string]string `json:"Labels"`
}

// ListImages lists images; filters as the daemon's ({"reference": {"brpanel/*"}, "dangling": {"true"}}).
func (c *Client) ListImages(ctx context.Context, filters map[string][]string) ([]ImageSummary, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if f := filtersJSON(filters); f != "" {
		q.Set("filters", f)
	}
	var out []ImageSummary
	err := c.do(ctx, request{method: http.MethodGet, path: "/images/json", query: q}, &out)
	return out, err
}

// TagImage adds the tag repo:tag to an image (name may be a tag or an ID).
func (c *Client) TagImage(ctx context.Context, name, repo, tag string) error {
	p, err := imagePath(name, "/tag")
	if err != nil {
		return err
	}
	if _, err := imagePath(repo, ""); err != nil {
		return err
	}
	if !segRe.MatchString(tag) {
		return fmt.Errorf("docker: tag inválida: %q", tag)
	}
	ctx, cancel := short(ctx)
	defer cancel()
	return c.do(ctx, request{method: http.MethodPost, path: p, query: url.Values{"repo": {repo}, "tag": {tag}}}, nil)
}

// ImageDelete is one entry of a removal answer.
type ImageDelete struct {
	Untagged string `json:"Untagged"`
	Deleted  string `json:"Deleted"`
}

// RemoveImage removes a tag (and the image when it was the last one). A 409 means a container
// uses it; callers that prune on a schedule ignore that.
func (c *Client) RemoveImage(ctx context.Context, name string, force bool) ([]ImageDelete, error) {
	p, err := imagePath(name, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	var out []ImageDelete
	err = c.do(ctx, request{method: http.MethodDelete, path: p, query: q}, &out)
	return out, err
}
