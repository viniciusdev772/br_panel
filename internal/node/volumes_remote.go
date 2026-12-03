package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// post sends a JSON request and returns the response for streaming. A refusal becomes an error.
func (r *Remote) post(ctx context.Context, path string, body io.Reader, ctype string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ctype)
	resp, err := r.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w (%s): %v", ErrUnreachable, r.name, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("servidor %s recusou: %s", r.name, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

func (r *Remote) simple(path string, in any) error {
	ctx, cancel := quick()
	defer cancel()
	var rep Reply
	if err := r.call(ctx, path, in, &rep); err != nil {
		return err
	}
	return replyErr(rep)
}

// PrepareVolume implements Storage.
func (r *Remote) PrepareVolume(path string, o Owner) error {
	return r.simple(PathVolumePrepare, VolumePrep{Path: path, Owner: o})
}

// PrepareFile implements Storage.
func (r *Remote) PrepareFile(path, content string, o Owner) error {
	return r.simple(PathMountFile, MountFileReq{Path: path, Content: content, Owner: o})
}

// PrepareMountPoint implements Storage.
func (r *Remote) PrepareMountPoint(path string, file bool) error {
	return r.simple(PathMountPoint, MountPointReq{Path: path, File: file})
}

// CheckBind implements Storage.
func (r *Remote) CheckBind(source string, docker bool) error {
	return r.simple(PathBindCheck, BindCheckReq{Source: source, Docker: docker})
}

// VolumeSwap implements Storage.
func (r *Remote) VolumeSwap(dir string) error {
	return r.simple(PathVolumeSwap, File{Path: dir})
}

// VolumeArchive implements Storage: the archive is copied to w as it arrives; its checksum and
// the outcome come in the trailers, so a stream cut short is an error and never a short archive.
func (r *Remote) VolumeArchive(ctx context.Context, req VolumeArchiveReq, w io.Writer) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	resp, err := r.post(ctx, PathVolumeArchive, bytes.NewReader(body), "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if _, err := io.Copy(w, resp.Body); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w (%s): a conexão caiu durante a cópia: %v", ErrUnreachable, r.name, err)
	}
	if msg := resp.Trailer.Get(VolumeErrTrailer); msg != "" {
		return "", errors.New(msg)
	}
	sum := resp.Trailer.Get(VolumeSumTrailer)
	if sum == "" {
		return "", fmt.Errorf("%w (%s): a cópia terminou sem resposta do agente", ErrUnreachable, r.name)
	}
	return sum, nil
}

// VolumeExtract implements Storage: r is sent as the request body (chunked, never held in memory).
func (r *Remote) VolumeExtract(ctx context.Context, req VolumeExtractReq, in io.Reader) (string, error) {
	resp, err := r.post(ctx, PathVolumeExtract+"?"+req.Query().Encode(), in, "application/gzip")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var rep ExtractReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rep); err != nil {
		return "", fmt.Errorf("%w (%s): sem resposta do agente: %v", ErrUnreachable, r.name, err)
	}
	if rep.Err != "" {
		return "", errors.New(rep.Err)
	}
	return rep.SHA256, nil
}

// Query is the URL form of the request (the body is the archive).
func (q VolumeExtractReq) Query() url.Values {
	v := url.Values{"dir": {q.Dir}}
	if q.Numeric {
		v.Set("numeric", "1")
	}
	if q.Owner.User != "" {
		v.Set("user", q.Owner.User)
	}
	if q.Owner.IDs {
		v.Set("ids", "1")
		v.Set("uid", strconv.Itoa(q.Owner.UID))
		v.Set("gid", strconv.Itoa(q.Owner.GID))
	}
	return v
}

// ParseVolumeExtract reads what Query wrote; anything unexpected is an error.
func ParseVolumeExtract(v url.Values) (VolumeExtractReq, error) {
	var q VolumeExtractReq
	for k := range v {
		switch k {
		case "dir", "numeric", "user", "ids", "uid", "gid":
		default:
			return q, fmt.Errorf("parâmetro %q não é aceito", k)
		}
	}
	q.Dir = v.Get("dir")
	q.Numeric = v.Get("numeric") == "1"
	q.Owner.User = v.Get("user")
	if v.Get("ids") == "1" {
		uid, e1 := strconv.Atoi(v.Get("uid"))
		gid, e2 := strconv.Atoi(v.Get("gid"))
		if e1 != nil || e2 != nil || uid < 0 || gid < 0 {
			return q, errors.New("uid/gid inválido")
		}
		q.Owner.IDs, q.Owner.UID, q.Owner.GID = true, uid, gid
	}
	return q, nil
}
