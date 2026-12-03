// Package mailservertest is a stand-in for the management API of Stalwart, written from the shapes
// in its documentation, for the tests of the mailserver package and of the HTTP handlers that use it.
package mailservertest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Fake is a stand-in for the management API, written from the documented shapes
// (https://stalw.art/docs/ref/map[string]any/*): JMAP "x:Type/get|set|query", singletons with id
// "singleton", Basic authentication, notCreated maps on refusal. It has NOT been compared with a
// running Stalwart.
type Fake struct {
	mu sync.Mutex
	t  *testing.T
	// User and Password are the Basic credentials the fake accepts.
	User     string
	Password string
	objs     map[string]map[string]map[string]any
	Singles  map[string]map[string]any
	next     int
	bodies   []string
	dkimPub  string // base64 of the RSA public key published in the zone
	// FailCreate makes /set create of a type answer notCreated (to test error reporting).
	FailCreate map[string]bool
	srv        *httptest.Server
}

var singletonTypes = map[string]bool{"SystemSettings": true, "Http": true, "DataRetention": true, "MtaSts": true, "MtaOutboundStrategy": true}

// New starts a fake with the default state of a fresh server (listeners 25 and 993, local and mx routes).
func New(t *testing.T) *Fake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	f := &Fake{t: t, User: "admin", Password: "senha-de-exemplo-admin", objs: map[string]map[string]map[string]any{}, FailCreate: map[string]bool{}, dkimPub: base64.StdEncoding.EncodeToString(der)}
	f.Singles = map[string]map[string]any{
		"SystemSettings":      {"defaultHostname": "localhost", "services": map[string]any{"imap": map[string]any{"cleartext": false}, "smtp": map[string]any{"cleartext": false}}},
		"Http":                {"clientIpSource": "peer"},
		"DataRetention":       {"backupTarget": map[string]any{"@type": "Disabled"}, "backupSchedule": map[string]any{"@type": "Daily", "hour": 3.0, "minute": 0.0}},
		"MtaSts":              {"mode": "testing", "maxAge": 604800000.0},
		"MtaOutboundStrategy": {"route": map[string]any{"else": "'mx'", "match": map[string]any{"0": map[string]any{"if": "is_local_domain(rcpt_domain)", "then": "'local'"}}}},
	}
	f.Add("NetworkListener", map[string]any{"name": "smtp", "protocol": "smtp", "bind": map[string]any{"[::]:25": true}})
	f.Add("NetworkListener", map[string]any{"name": "imaps", "protocol": "imap", "bind": map[string]any{"[::]:993": true}})
	f.Add("MtaRoute", map[string]any{"@type": "Local", "name": "local"})
	f.Add("MtaRoute", map[string]any{"@type": "Mx", "name": "mx"})
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *Fake) Add(typ string, o map[string]any) string {
	if f.objs[typ] == nil {
		f.objs[typ] = map[string]map[string]any{}
	}
	f.next++
	id := fmt.Sprintf("id%d", f.next)
	o["id"] = id
	f.objs[typ][id] = o
	return id
}

// Count is how many objects of a type exist.
func (f *Fake) Count(typ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objs[typ])
}

// Objects lists the objects of a type.
func (f *Fake) Objects(typ string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, o := range f.objs[typ] {
		out = append(out, o)
	}
	return out
}

// ByName finds an object by its name field (nil when absent).
func (f *Fake) ByName(typ, name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.objs[typ] {
		if str(o, "name") == name {
			return o
		}
	}
	return nil
}

// URL is the address of the fake (a loopback http address).
func (f *Fake) URL() string { return f.srv.URL }

func str(o map[string]any, k string) string { s, _ := o[k].(string); return s }

func (f *Fake) zoneOf(d map[string]any) string {
	dom := str(d, "name")
	txt := "v=DKIM1; k=rsa; p=" + f.dkimPub
	var parts []string
	for len(txt) > 255 {
		parts = append(parts, `"`+txt[:255]+`"`)
		txt = txt[255:]
	}
	parts = append(parts, `"`+txt+`"`)
	return strings.Join([]string{
		"; zone file for " + dom,
		"$ORIGIN " + dom + ".",
		"@ 3600 IN MX 10 mail." + dom + ".",
		`@ 3600 IN TXT "v=spf1 mx -all"`,
		"mail 3600 IN TXT \"v=spf1 a -all\"",
		"rsa2026._domainkey 3600 IN TXT " + strings.Join(parts, " "),
		`_dmarc 3600 IN TXT "v=DMARC1; p=none; rua=mailto:postmaster@` + dom + `"`,
		`_mta-sts 3600 IN TXT "v=STSv1; id=1"`,
		`_smtp._tls 3600 IN TXT "v=TLSRPTv1; rua=mailto:postmaster@` + dom + `"`,
		"_imaps._tcp 3600 IN SRV 0 1 993 mail." + dom + ".",
		"autoconfig 3600 IN CNAME mail." + dom + ".",
		"",
	}, "\n")
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, p, ok := r.BasicAuth()
	if r.URL.Path != "/jmap/" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	if !ok || u != f.User || p != f.Password {
		w.Header().Set("WWW-Authenticate", `Bearer realm="Stalwart Server"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Using       []string `json:"using"`
		MethodCalls [][]any  `json:"methodCalls"`
	}
	buf := new(strings.Builder)
	dec := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		http.Error(w, "bad", 400)
		return
	}
	buf.Write(raw)
	f.bodies = append(f.bodies, buf.String())
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Using) != 2 || req.Using[1] != "urn:stalwart:jmap" {
		http.Error(w, "bad", 400)
		return
	}
	var out [][]any
	for _, mc := range req.MethodCalls {
		name, _ := mc[0].(string)
		args, _ := mc[1].(map[string]any)
		out = append(out, []any{name, f.method(name, args), mc[2]})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out})
}

func (f *Fake) method(name string, args map[string]any) any {
	rest, ok := strings.CutPrefix(name, "x:")
	typ, op, _ := strings.Cut(rest, "/")
	if !ok || typ == "" {
		return map[string]any{"type": "unknownMethod"}
	}
	switch op {
	case "query":
		var ids []string
		filter, _ := args["filter"].(map[string]any)
		for id, o := range f.objs[typ] {
			if fl, ok := filter["name"].(string); ok && !strings.Contains(str(o, "name"), fl) {
				continue
			}
			if fl, ok := filter["domainId"].(string); ok && str(o, "domainId") != fl {
				continue
			}
			ids = append(ids, id)
		}
		return map[string]any{"ids": ids, "total": len(ids)}
	case "get":
		var list []any
		for _, id := range args["ids"].([]any) {
			if singletonTypes[typ] {
				o := map[string]any{"id": "singleton"}
				for k, v := range f.Singles[typ] {
					o[k] = v
				}
				list = append(list, o)
				continue
			}
			if o, ok := f.objs[typ][id.(string)]; ok {
				c := map[string]any{}
				for k, v := range o {
					c[k] = v
				}
				if typ == "Domain" {
					c["dnsZoneFile"] = f.zoneOf(o)
				}
				list = append(list, c)
			}
		}
		return map[string]any{"list": list, "notFound": []string{}}
	case "set":
		return f.set(typ, args)
	}
	return map[string]any{"type": "unknownMethod"}
}

func (f *Fake) set(typ string, args map[string]any) any {
	res := map[string]any{}
	if cr, ok := args["create"].(map[string]any); ok {
		created, notCreated := map[string]any{}, map[string]any{}
		for cid, v := range cr {
			fields, _ := v.(map[string]any)
			switch {
			case f.FailCreate[typ]:
				notCreated[cid] = map[string]any{"type": "invalidProperties", "description": "recusado pelo teste", "properties": []string{"name"}}
			case typ == "Account" && f.objs["Domain"][fmt.Sprint(fields["domainId"])] == nil:
				notCreated[cid] = map[string]any{"type": "invalidProperties", "properties": []string{"domainId"}}
			case typ == "Domain" && f.dupDomain(fields):
				notCreated[cid] = map[string]any{"type": "primaryKeyViolation"}
			default:
				if typ == "Account" && fields["@type"] == nil {
					notCreated[cid] = map[string]any{"type": "invalidProperties", "properties": []string{"@type"}}
					continue
				}
				id := f.Add(typ, map[string]any(fields))
				created[cid] = map[string]any{"id": id}
			}
		}
		res["created"], res["notCreated"] = created, notCreated
	}
	if up, ok := args["update"].(map[string]any); ok {
		updated, notUpdated := map[string]any{}, map[string]any{}
		for id, v := range up {
			fields, _ := v.(map[string]any)
			target := f.objs[typ][id]
			if singletonTypes[typ] && id == "singleton" {
				target = f.Singles[typ]
			}
			if target == nil {
				notUpdated[id] = map[string]any{"type": "notFound"}
				continue
			}
			for k, val := range fields {
				target[k] = val
			}
			updated[id] = nil
		}
		res["updated"], res["notUpdated"] = updated, notUpdated
	}
	if de, ok := args["destroy"].([]any); ok {
		var destroyed []string
		notDestroyed := map[string]any{}
		for _, id := range de {
			if _, ok := f.objs[typ][id.(string)]; !ok {
				notDestroyed[id.(string)] = map[string]any{"type": "notFound"}
				continue
			}
			delete(f.objs[typ], id.(string))
			destroyed = append(destroyed, id.(string))
		}
		res["destroyed"], res["notDestroyed"] = destroyed, notDestroyed
	}
	return res
}

func (f *Fake) dupDomain(fields map[string]any) bool {
	for _, o := range f.objs["Domain"] {
		if str(o, "name") == fields["name"] {
			return true
		}
	}
	return false
}

// Requests are the raw bodies received so far.
func (f *Fake) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.bodies...)
}
