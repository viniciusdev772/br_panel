package dbengine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// PrivateHost is how apps on the same server reach a database.
const PrivateHost = "127.0.0.1"

var refRe = regexp.MustCompile(`\$\{\{\s*([a-z][a-z0-9-]{1,31})\.([A-Z][A-Z0-9_]*)\s*\}\}`)

// Vars returns the variables a database offers to other services, in the spirit of
// "reference variables": ${{<name>.<VAR>}}. host is the address apps should use.
func Vars(d store.Database, host string) map[string]string { return VarsAt(d, host, d.Port) }

// VarsAt is Vars for a client that reaches the database at host:port instead of 127.0.0.1:<d.Port>
// (a container does: the address differs per runtime, see ResolveFor).
func VarsAt(d store.Database, host string, port int) map[string]string {
	d.Port = port // the engines build the URL from the instance's port
	inst := Instance{Database: d}
	vars := map[string]string{
		"HOST": host, "PORT": fmt.Sprint(port), "USER": d.Username, "PASSWORD": d.Password, "DATABASE": d.DBName,
	}
	if e, err := engineOf(Kind(d.Kind)); err == nil {
		u := e.url(inst, host)
		vars["URL"] = u
		if spec, ok := SpecOf(Kind(d.Kind)); ok && spec.URLVar != "" {
			vars[spec.URLVar] = u
		}
		if Kind(d.Kind) == MongoDB {
			vars["MONGODB_URI"] = u
		}
	}
	return vars
}

// VarNames lists a database's variable names, sorted (URL first).
func VarNames(d store.Database) []string {
	var names []string
	for k := range Vars(d, PrivateHost) {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == "URL") != (names[j] == "URL") {
			return names[i] == "URL"
		}
		return names[i] < names[j]
	})
	return names
}

// Target says who reads the resolved value. The zero value is a process on the host (a systemd
// app, the CLI, a backup): databases are at 127.0.0.1 on their own port.
type Target struct {
	// Docker is true for an app that runs in a container, where 127.0.0.1 is the container itself.
	Docker bool
	// Gateways maps a systemd database name to the gateway of its brpanel-hostdb-<db> network:
	// the address a container reaches that database at (see hostfwd.go).
	Gateways map[string]string
}

// hostPort is where a client of kind t reaches database d.
//
//	systemd app, any DB        127.0.0.1 : d.Port   (a docker DB publishes on 127.0.0.1:d.Port too)
//	docker app,  docker DB     <name>    : engine port, over the shared brpanel-db-<name> network
//	docker app,  systemd DB    <gateway> : d.Port, through the forwarder on the host network
func (t Target) hostPort(d store.Database) (host string, port int, ok bool) {
	switch {
	case !t.Docker:
		return PrivateHost, d.Port, true
	case d.Runtime == store.RuntimeDocker:
		return d.Name, StandardPort(Kind(d.Kind)), true
	}
	gw := t.Gateways[d.Name]
	return gw, d.Port, gw != ""
}

// Resolve substitutes ${{db.VAR}} references in value for a process on the host. Unknown
// references are reported and left as is.
func Resolve(value string, dbs []store.Database) (string, []string) {
	return ResolveFor(value, dbs, Target{})
}

// ResolveFor is Resolve for the runtime of the reader t. A reference to a systemd database from a
// container whose gateway is not known is reported as unknown rather than pointing the app at its
// own loopback.
func ResolveFor(value string, dbs []store.Database, t Target) (string, []string) {
	byName := map[string]store.Database{}
	for _, d := range dbs {
		byName[d.Name] = d
	}
	var unknown []string
	out := refRe.ReplaceAllStringFunc(value, func(m string) string {
		sub := refRe.FindStringSubmatch(m)
		d, ok := byName[sub[1]]
		if ok {
			if host, port, ok := t.hostPort(d); ok {
				if v, ok := VarsAt(d, host, port)[sub[2]]; ok {
					return v
				}
			}
		}
		unknown = append(unknown, sub[1]+"."+sub[2])
		return m
	})
	return out, unknown
}

// References lists the database names mentioned in text (deduplicated, in order of appearance).
func References(text string) []string {
	var names []string
	seen := map[string]bool{}
	for _, m := range refRe.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	return names
}

// CheckRefs returns an error naming references that do not exist.
func CheckRefs(text string, dbs []store.Database) error {
	_, unknown := Resolve(text, dbs)
	if len(unknown) > 0 {
		return fmt.Errorf("referência de variável inexistente: %s", strings.Join(unknown, ", "))
	}
	return nil
}
