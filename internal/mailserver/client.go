// Package mailserver provisions and reads a Stalwart mail server through its management API
// (JMAP objects with the "x:" prefix, capability urn:stalwart:jmap, documented at
// https://stalw.art/docs/ref/object/ and https://stalw.art/docs/management/cli/).
//
// The panel talks to the server only over the private path it already uses for the health gate
// and for Nginx (loopback, or the WireGuard address of another server), with the Basic
// credentials of the recovery administrator. Every operation is idempotent: it looks the object
// up first and only creates or changes what differs.
//
// NOTE: the request and response shapes follow the published documentation and were NOT checked
// against a running Stalwart (see docs of the template); the tests use a fake server written from
// the same pages.
package mailserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Capabilities sent in "using".
var capabilities = []string{"urn:ietf:params:jmap:core", "urn:stalwart:jmap"}

// maxResponse caps what is read from the server (the zone file and object lists are small).
const maxResponse = 4 << 20

// ErrAuth means the administrator credential was refused.
var ErrAuth = errors.New("o servidor de e-mail recusou o usuário e a senha do administrador")

// Client is a connection to the management API of one Stalwart.
type Client struct {
	base     string
	user, pw string
	hc       *http.Client
}

// New checks baseURL and returns a client. The URL must be plain http to a loopback or private
// address (never a name, never the internet): the Basic credential travels in the clear.
func New(baseURL, user, password string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("endereço da API de gestão inválido: %q", baseURL)
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !(ip.IsLoopback() || ip.IsPrivate()) {
		return nil, fmt.Errorf("a API de gestão só é acessada por endereço interno (loopback ou rede privada): %q", baseURL)
	}
	if user == "" || password == "" || strings.ContainsAny(user, ":\r\n") || strings.ContainsAny(password, "\r\n\x00") {
		return nil, errors.New("usuário ou senha do administrador inválidos")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	cp := *hc
	// Never follow a redirect: the Authorization header would go wherever it points.
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: "http://" + net.JoinHostPort(u.Hostname(), u.Port()), user: user, pw: password, hc: &cp}, nil
}

// call is one JMAP method call.
type call struct {
	Method string
	Args   map[string]any
}

// ServerError is an error the server reported for a method or an object.
type ServerError struct {
	Method, Type, Description string
	Properties                []string
}

func (e *ServerError) Error() string {
	s := e.Method + ": " + e.Type
	if e.Description != "" {
		s += ": " + e.Description
	}
	if len(e.Properties) > 0 {
		s += " (" + strings.Join(e.Properties, ", ") + ")"
	}
	return s
}

// do sends the calls in one request and returns the argument object of each response, in order.
func (c *Client) do(ctx context.Context, calls ...call) ([]map[string]json.RawMessage, error) {
	req := struct {
		Using       []string `json:"using"`
		MethodCalls [][]any  `json:"methodCalls"`
	}{Using: capabilities}
	for i, cl := range calls {
		req.MethodCalls = append(req.MethodCalls, []any{cl.Method, cl.Args, fmt.Sprintf("c%d", i)})
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/jmap/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hr.SetBasicAuth(c.user, c.pw)
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(hr)
	if err != nil {
		return nil, fmt.Errorf("sem resposta do servidor de e-mail: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrAuth
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("o servidor de e-mail respondeu %d", resp.StatusCode)
	}
	var out struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("resposta inesperada do servidor de e-mail: %w", err)
	}
	if len(out.MethodResponses) != len(calls) {
		return nil, fmt.Errorf("resposta inesperada do servidor de e-mail: %d respostas para %d pedidos", len(out.MethodResponses), len(calls))
	}
	res := make([]map[string]json.RawMessage, len(calls))
	for i, mr := range out.MethodResponses {
		if len(mr) < 2 {
			return nil, errors.New("resposta inesperada do servidor de e-mail")
		}
		var name string
		_ = json.Unmarshal(mr[0], &name)
		var args map[string]json.RawMessage
		if err := json.Unmarshal(mr[1], &args); err != nil {
			return nil, errors.New("resposta inesperada do servidor de e-mail")
		}
		if name == "error" {
			se := &ServerError{Method: calls[i].Method}
			_ = json.Unmarshal(args["type"], &se.Type)
			_ = json.Unmarshal(args["description"], &se.Description)
			return nil, se
		}
		res[i] = args
	}
	return res, nil
}

// object is a JMAP object as the server returns it.
type object map[string]any

func (o object) str(k string) string { s, _ := o[k].(string); return s }
func (o object) obj(k string) object {
	m, _ := o[k].(map[string]any)
	return object(m)
}

// query lists the ids of an object type that match filter (nil = all).
func (c *Client) query(ctx context.Context, typ string, filter map[string]any) ([]string, error) {
	if filter == nil {
		filter = map[string]any{}
	}
	res, err := c.do(ctx, call{"x:" + typ + "/query", map[string]any{"filter": filter}})
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(res[0]["ids"], &ids); err != nil {
		return nil, fmt.Errorf("x:%s/query: resposta sem ids", typ)
	}
	return ids, nil
}

// get reads objects by id.
func (c *Client) get(ctx context.Context, typ string, ids []string) ([]object, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	res, err := c.do(ctx, call{"x:" + typ + "/get", map[string]any{"ids": ids}})
	if err != nil {
		return nil, err
	}
	var list []object
	if err := json.Unmarshal(res[0]["list"], &list); err != nil {
		return nil, fmt.Errorf("x:%s/get: resposta sem lista", typ)
	}
	return list, nil
}

// all is query followed by get.
func (c *Client) all(ctx context.Context, typ string, filter map[string]any) ([]object, error) {
	ids, err := c.query(ctx, typ, filter)
	if err != nil {
		return nil, err
	}
	return c.get(ctx, typ, ids)
}

// singleton reads an object that exists once per server (id "singleton").
func (c *Client) singleton(ctx context.Context, typ string) (object, error) {
	list, err := c.get(ctx, typ, []string{"singleton"})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("x:%s: o servidor não devolveu o objeto", typ)
	}
	return list[0], nil
}

// create makes one object and returns its id.
func (c *Client) create(ctx context.Context, typ string, fields map[string]any) (string, error) {
	res, err := c.do(ctx, call{"x:" + typ + "/set", map[string]any{"create": map[string]any{"new1": fields}}})
	if err != nil {
		return "", err
	}
	if err := setErrors(typ, res[0], "notCreated"); err != nil {
		return "", err
	}
	var created map[string]struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(res[0]["created"], &created); err != nil || created["new1"].ID == "" {
		return "", fmt.Errorf("x:%s/set: o servidor não devolveu o id", typ)
	}
	return created["new1"].ID, nil
}

// update changes fields of one object (or of a singleton, with id "singleton").
func (c *Client) update(ctx context.Context, typ, id string, fields map[string]any) error {
	res, err := c.do(ctx, call{"x:" + typ + "/set", map[string]any{"update": map[string]any{id: fields}}})
	if err != nil {
		return err
	}
	return setErrors(typ, res[0], "notUpdated")
}

// destroy deletes one object.
func (c *Client) destroy(ctx context.Context, typ, id string) error {
	res, err := c.do(ctx, call{"x:" + typ + "/set", map[string]any{"destroy": []string{id}}})
	if err != nil {
		return err
	}
	return setErrors(typ, res[0], "notDestroyed")
}

// action runs a server action (ReloadSettings, ReloadTlsCertificates).
func (c *Client) action(ctx context.Context, kind string) error {
	res, err := c.do(ctx, call{"x:Action/set", map[string]any{"create": map[string]any{"new1": map[string]any{"@type": kind}}}})
	if err != nil {
		return err
	}
	return setErrors("Action", res[0], "notCreated") // an action answers without an object id of interest
}

// setErrors turns the notCreated/notUpdated/notDestroyed map of a /set answer into an error.
func setErrors(typ string, res map[string]json.RawMessage, key string) error {
	raw, ok := res[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	var m map[string]struct {
		Type        string   `json:"type"`
		Description string   `json:"description"`
		Properties  []string `json:"properties"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	e := m[keys[0]]
	return &ServerError{Method: "x:" + typ + "/set", Type: e.Type, Description: e.Description, Properties: e.Properties}
}
