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

var refRe = regexp.MustCompile(`\$\{\{\s*([a-z][a-z0-9-]{1,31})\.(?:users\.([a-z][a-z0-9_]{0,30})\.)?([A-Z][A-Z0-9_]*)\s*\}\}`)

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
	if d.PoolPort > 0 && Kind(d.Kind) == Postgres { // the pooler's own variables; the others stay as they are
		for k, v := range poolVarsAt(d, host, d.PoolPort) {
			vars[k] = v
		}
	}
	return vars
}

// varsOf is VarsAt for the main account (user == "") or for an extra account of d, referenced as
// ${{db.users.<user>.VAR}}. An account that does not exist yields no variables.
func varsOf(d store.Database, user, host string, port int) map[string]string {
	if user == "" {
		return VarsAt(d, host, port)
	}
	for _, u := range d.Users {
		if u.Name == user {
			d.Username, d.Password, d.DBName = u.Name, u.Password, u.DBName
			return VarsAt(d, host, port)
		}
	}
	return nil
}

// refLabel names a reference for error messages: "db.VAR" or "db.users.<user>.VAR".
func refLabel(sub []string) string {
	if sub[2] != "" {
		return sub[1] + ".users." + sub[2] + "." + sub[3]
	}
	return sub[1] + "." + sub[3]
}

// UserRef is the reference an app uses for an extra account of database db.
func UserRef(db, user, variable string) string {
	return "${{" + db + ".users." + user + "." + variable + "}}"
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
	// Node is the server the reader runs on ("" = the panel's own) and NodeIPs the address of
	// every server in the private network: a database on another server is reached there (see
	// hostPort). TargetForNode fills both.
	Node    string
	NodeIPs map[string]string
	// HubIP is the panel's own address in the private network ("" while no server has joined it):
	// where a process on another server reaches a database of the panel's server.
	HubIP string
}

// TargetForNode is the Target of a process on the server called node ("" = the panel's own).
func TargetForNode(node string, nodes []store.Node) Target {
	t := Target{Node: node, NodeIPs: map[string]string{}}
	for _, n := range nodes {
		if n.WGIP != "" && n.WGPubKey != "" {
			t.NodeIPs[n.Name] = n.WGIP
			t.HubIP = store.WGHub
		}
	}
	return t
}

// hostPort is where a client of kind t reaches database d.
//
//	systemd app, any DB        127.0.0.1 : d.Port   (a docker DB publishes on 127.0.0.1:d.Port too)
//	docker app,  docker DB     <name>    : engine port, over the shared brpanel-db-<name> network
//	docker app,  systemd DB    <gateway> : d.Port, through the forwarder on the host network
//	DB on another server       127.0.0.1 : d.Port   for a process on that same server (not MariaDB,
//	                           which listens on the private address only) and <wg ip> : d.Port
//	                           for everyone else, through the private network (via the panel's
//	                           server when both ends are other servers)
//	DB of the panel's server   <hub ip> : d.Port for a process on another server: 10.77.0.1, where
//	                           ExposeOnHub puts a forwarder (unknown while no server joined)
func (t Target) hostPort(d store.Database) (host string, port int, ok bool) {
	switch {
	case d.Node != "":
		// A systemd MariaDB listens on the private address only; its container publishes on loopback too.
		if !t.Docker && t.Node == d.Node && (Kind(d.Kind) != MySQL || isDockerDB(d)) {
			return PrivateHost, d.Port, true
		}
		ip := t.NodeIPs[d.Node]
		return ip, d.Port, ip != ""
	case t.Node != "":
		// A database of the panel's own server listens on its loopback, which on another server is
		// that server itself: it is reached at the panel's address of the private network, where
		// ExposeOnHub puts a forwarder. Without that network the reference is reported instead.
		return t.HubIP, d.Port, t.HubIP != ""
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
		if ok && sub[2] == "" && isPoolVar(sub[3]) { // sub[2] is the extra user, sub[3] the variable
			if host, port, ok := t.poolHostPort(d); ok {
				if v, ok := poolVarsAt(d, host, port)[sub[3]]; ok {
					return v
				}
			}
		} else if ok {
			if host, port, ok := t.hostPort(d); ok {
				if v, ok := varsOf(d, sub[2], host, port)[sub[3]]; ok {
					return v
				}
			}
		}
		unknown = append(unknown, refLabel(sub))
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
	byName := map[string]store.Database{}
	for _, d := range dbs {
		byName[d.Name] = d
	}
	var unknown []string
	for _, m := range refRe.FindAllStringSubmatch(text, -1) { // existence only: where it points depends on the reader
		d, ok := byName[m[1]]
		if _, has := varsOf(d, m[2], PrivateHost, d.Port)[m[3]]; !ok || !has {
			unknown = append(unknown, refLabel(m))
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("referência de variável inexistente: %s", strings.Join(unknown, ", "))
	}
	return nil
}
