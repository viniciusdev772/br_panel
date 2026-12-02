package docker

import (
	"context"
	"net/http"
	"net/url"
)

// NetworkSpec describes a bridge network the panel creates (brpanel-app-<app>, brpanel-db-<name>,
// brpanel-hostdb-<db>).
type NetworkSpec struct {
	Name string
	// Subnet pins the address range (CIDR); empty lets Docker pick from its pools.
	Subnet string
	// Gateway is optional and only used with Subnet.
	Gateway  string
	Labels   map[string]string
	Internal bool
}

// NetworkInfo is a network as the daemon reports it.
type NetworkInfo struct {
	ID       string            `json:"Id"`
	Name     string            `json:"Name"`
	Driver   string            `json:"Driver"`
	Internal bool              `json:"Internal"`
	Labels   map[string]string `json:"Labels"`
	IPAM     struct {
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
		} `json:"Config"`
	} `json:"IPAM"`
	Containers map[string]struct {
		Name        string `json:"Name"`
		IPv4Address string `json:"IPv4Address"`
	} `json:"Containers"`
}

// Gateway returns the first IPv4 gateway of the network ("" when unknown).
func (n NetworkInfo) Gateway() string {
	for _, c := range n.IPAM.Config {
		if c.Gateway != "" {
			return c.Gateway
		}
	}
	return ""
}

// InspectNetwork returns a network by name or ID; IsNotFound when absent.
func (c *Client) InspectNetwork(ctx context.Context, name string) (NetworkInfo, error) {
	p, err := segPath("rede", "/networks/", name, "")
	if err != nil {
		return NetworkInfo{}, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	var v NetworkInfo
	err = c.do(ctx, request{method: http.MethodGet, path: p}, &v)
	return v, err
}

// ListNetworks lists networks; filters as the daemon's ({"label": {"brpanel.managed=1"}}).
func (c *Client) ListNetworks(ctx context.Context, filters map[string][]string) ([]NetworkInfo, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if f := filtersJSON(filters); f != "" {
		q.Set("filters", f)
	}
	var out []NetworkInfo
	err := c.do(ctx, request{method: http.MethodGet, path: "/networks", query: q}, &out)
	return out, err
}

// EnsureNetwork returns the network named spec.Name, creating it when absent. It is idempotent
// and safe against two callers racing (a 409 on create is resolved by inspecting again).
func (c *Client) EnsureNetwork(ctx context.Context, spec NetworkSpec) (NetworkInfo, error) {
	if n, err := c.InspectNetwork(ctx, spec.Name); err == nil {
		return n, nil
	} else if !IsNotFound(err) {
		return NetworkInfo{}, err
	}
	body := map[string]any{"Name": spec.Name, "Driver": "bridge", "CheckDuplicate": true, "Internal": spec.Internal}
	if len(spec.Labels) > 0 {
		body["Labels"] = spec.Labels
	}
	if spec.Subnet != "" {
		cfg := map[string]string{"Subnet": spec.Subnet}
		if spec.Gateway != "" {
			cfg["Gateway"] = spec.Gateway
		}
		body["IPAM"] = map[string]any{"Driver": "default", "Config": []map[string]string{cfg}}
	}
	cctx, cancel := short(ctx)
	defer cancel()
	err := c.do(cctx, request{method: http.MethodPost, path: "/networks/create", body: body}, nil)
	if err != nil && !IsConflict(err) {
		return NetworkInfo{}, err
	}
	return c.InspectNetwork(ctx, spec.Name)
}

// ConnectNetwork attaches a container to a network with DNS aliases. Already being attached is
// not an error.
func (c *Client) ConnectNetwork(ctx context.Context, network, container string, aliases []string) error {
	p, err := segPath("rede", "/networks/", network, "/connect")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	ep := map[string]any{}
	if len(aliases) > 0 {
		ep["Aliases"] = aliases
	}
	err = c.do(ctx, request{method: http.MethodPost, path: p,
		body: map[string]any{"Container": container, "EndpointConfig": ep}}, nil)
	if err != nil && apiStatus(err) == http.StatusForbidden {
		return nil // "endpoint ... already exists in network": Docker answers 403
	}
	return err
}

// DisconnectNetwork detaches a container from a network.
func (c *Client) DisconnectNetwork(ctx context.Context, network, container string, force bool) error {
	p, err := segPath("rede", "/networks/", network, "/disconnect")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	return c.do(ctx, request{method: http.MethodPost, path: p,
		body: map[string]any{"Container": container, "Force": force}}, nil)
}

// RemoveNetwork deletes a network (409/403 while containers are attached).
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	p, err := segPath("rede", "/networks/", name, "")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	return c.do(ctx, request{method: http.MethodDelete, path: p}, nil)
}
