package docker

import (
	"context"
	"net/http"
	"net/url"
)

// VolumeInfo is a Docker volume.
type VolumeInfo struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Mountpoint string            `json:"Mountpoint"`
	CreatedAt  string            `json:"CreatedAt"`
	Labels     map[string]string `json:"Labels"`
	UsageData  *struct {
		Size     int64 `json:"Size"`
		RefCount int64 `json:"RefCount"`
	} `json:"UsageData"`
}

// CreateVolume creates a local volume (idempotent: creating an existing one with the same
// settings returns it).
func (c *Client) CreateVolume(ctx context.Context, name string, labels map[string]string) (VolumeInfo, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	var v VolumeInfo
	body := map[string]any{"Name": name, "Driver": "local"}
	if len(labels) > 0 {
		body["Labels"] = labels
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/volumes/create", body: body}, &v)
	return v, err
}

// InspectVolume returns a volume; IsNotFound when absent.
func (c *Client) InspectVolume(ctx context.Context, name string) (VolumeInfo, error) {
	p, err := segPath("volume", "/volumes/", name, "")
	if err != nil {
		return VolumeInfo{}, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	var v VolumeInfo
	err = c.do(ctx, request{method: http.MethodGet, path: p}, &v)
	return v, err
}

// ListVolumes lists volumes; filters as the daemon's ({"label": {"brpanel.app=x"}}).
func (c *Client) ListVolumes(ctx context.Context, filters map[string][]string) ([]VolumeInfo, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if f := filtersJSON(filters); f != "" {
		q.Set("filters", f)
	}
	var out struct {
		Volumes []VolumeInfo `json:"Volumes"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/volumes", query: q}, &out)
	return out.Volumes, err
}

// RemoveVolume deletes a volume (409 while a container uses it).
func (c *Client) RemoveVolume(ctx context.Context, name string, force bool) error {
	p, err := segPath("volume", "/volumes/", name, "")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	return c.do(ctx, request{method: http.MethodDelete, path: p, query: q}, nil)
}
