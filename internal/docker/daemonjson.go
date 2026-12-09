package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// DefaultDaemonPath is where the Docker Engine reads its configuration.
const DefaultDaemonPath = "/etc/docker/daemon.json"

// DaemonOpts chooses what the panel wants in daemon.json.
type DaemonOpts struct {
	Mirror     bool           // registry-mirrors: ["https://mirror.gcr.io"] (opt-in: the only fix for Hub rate limits)
	Pool       netip.Prefix   // default-address-pools base (a /16); invalid = leave the pools alone
	KeepGB     int            // builder.gc defaultKeepStorage in GB; 0 = leave the build cache GC alone
	ExtraLabel map[string]any // reserved for tests; nothing in the panel sets it
}

// WantedDaemonConfig is the set of keys the panel would like to see in daemon.json. It is only a
// wish: MergeDaemonConfig never overrides a key the admin already has.
func WantedDaemonConfig(o DaemonOpts) map[string]any {
	w := map[string]any{
		"live-restore": true,
		"log-driver":   "local",
		"log-opts":     map[string]any{"max-size": "10m", "max-file": "3"},
		"default-ulimits": map[string]any{
			"nofile": map[string]any{"Name": "nofile", "Hard": 65536, "Soft": 65536},
		},
	}
	if o.KeepGB > 0 {
		w["builder"] = map[string]any{"gc": map[string]any{"enabled": true, "defaultKeepStorage": strconv.Itoa(o.KeepGB) + "GB"}}
	}
	if o.Pool.IsValid() {
		w["default-address-pools"] = []any{map[string]any{"base": o.Pool.String(), "size": 24}}
	}
	if o.Mirror {
		w["registry-mirrors"] = []any{"https://mirror.gcr.io"}
	}
	for k, v := range o.ExtraLabel {
		w[k] = v
	}
	return w
}

// MergeDaemonConfig adds to existing (the content of daemon.json, possibly empty) every key of
// wanted that is absent, recursing into objects so `builder` keeps the admin's other settings.
// It never overrides a key the admin set. changes lists the dotted names that were added ("live-restore",
// "builder.gc"); when it is empty merged is existing, byte for byte, so an untouched file is not
// reformatted. The output of a merge merged again produces no changes.
func MergeDaemonConfig(existing []byte, wanted map[string]any) (merged []byte, changes []string, err error) {
	cur := map[string]any{}
	if len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber() // keep large and exact numbers as they were written
		if err := dec.Decode(&cur); err != nil {
			return nil, nil, fmt.Errorf("daemon.json inválido: %w (corrija o arquivo ou apague-o; o painel não altera um arquivo que não consegue ler)", err)
		}
		if dec.More() {
			return nil, nil, errors.New("daemon.json inválido: há conteúdo depois do objeto JSON")
		}
		if cur == nil {
			cur = map[string]any{}
		}
	}
	// log-opts only make sense for the drivers that understand them; never add them to syslog,
	// journald, etc. that the admin chose.
	skipLogOpts := false
	if d, ok := cur["log-driver"].(string); ok && d != "local" && d != "json-file" {
		skipLogOpts = true
	}
	mergeMissing(cur, wanted, "", &changes, skipLogOpts)
	sort.Strings(changes)
	if len(changes) == 0 {
		return existing, nil, nil
	}
	out, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(out, '\n'), changes, nil
}

func mergeMissing(dst, src map[string]any, prefix string, changes *[]string, skipLogOpts bool) {
	for k, v := range src {
		if prefix == "" && k == "log-opts" && skipLogOpts {
			continue
		}
		have, ok := dst[k]
		if !ok {
			dst[k] = v
			*changes = append(*changes, prefix+k)
			continue
		}
		// Only builder.gc is filled key by key; every other admin object (ulimits, log-opts) is final.
		hm, ok1 := have.(map[string]any)
		wm, ok2 := v.(map[string]any)
		if ok1 && ok2 && (prefix+k == "builder" || prefix+k == "builder.gc") {
			mergeMissing(hm, wm, prefix+k+".", changes, skipLogOpts)
		}
	}
}

// reloadable are the daemon.json keys the Engine picks up on SIGHUP. Everything else needs a
// restart (and, once live-restore is on, a restart no longer kills the containers).
var reloadable = map[string]bool{
	"live-restore": true, "registry-mirrors": true, "insecure-registries": true, "labels": true, "debug": true,
	"shutdown-timeout": true, "features": true,
}

func reloads(key string) bool {
	return reloadable[key] || strings.HasPrefix(key, "max-concurrent-") || strings.HasPrefix(key, "max-download-")
}

// ClassifyChanges splits MergeDaemonConfig's changes into what a reload applies and what waits
// for the next Docker restart.
func ClassifyChanges(changes []string) (reload, restart []string) {
	for _, c := range changes {
		top, _, _ := strings.Cut(c, ".")
		if reloads(top) {
			reload = append(reload, c)
		} else {
			restart = append(restart, c)
		}
	}
	return
}

// ---- address pool picker ----

// poolCandidates are the /16 blocks tried, in order: private space well away from the 10.0.x.x
// and 10.1.x.x ranges that VPS providers and home networks use.
func poolCandidates() []netip.Prefix {
	var out []netip.Prefix
	for i := 200; i < 240; i++ {
		out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i), 0, 0}), 16))
	}
	return out
}

// PickPool returns the first RFC 1918 /16 that overlaps none of used (routes and interface
// addresses of the host). ok is false when every candidate is taken. It never returns a public
// range.
func PickPool(used []netip.Prefix) (netip.Prefix, bool) {
	for _, c := range poolCandidates() {
		clash := false
		for _, u := range used {
			if u.IsValid() && u.Bits() > 0 && u.Overlaps(c) {
				clash = true
				break
			}
		}
		if !clash {
			return c, true
		}
	}
	return netip.Prefix{}, false
}

// ParseProcRoutes reads the text of /proc/net/route (IPv4) into prefixes. The default route
// (0.0.0.0/0) is left out: it overlaps everything and says nothing about which blocks are taken.
func ParseProcRoutes(text string) []netip.Prefix {
	var out []netip.Prefix
	for i, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 {
			continue
		}
		dst, err1 := strconv.ParseUint(f[1], 16, 32)
		mask, err2 := strconv.ParseUint(f[7], 16, 32)
		if err1 != nil || err2 != nil || mask == 0 {
			continue
		}
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(dst))
		var m [4]byte
		binary.LittleEndian.PutUint32(m[:], uint32(mask))
		bits, size := net.IPMask(m[:]).Size()
		if size != 32 {
			continue
		}
		out = append(out, netip.PrefixFrom(netip.AddrFrom4(b), bits).Masked())
	}
	return out
}

// HostPrefixes collects what the host already uses: IPv4 routes and interface networks.
func HostPrefixes() []netip.Prefix {
	var out []netip.Prefix
	if b, err := os.ReadFile("/proc/net/route"); err == nil {
		out = append(out, ParseProcRoutes(string(b))...)
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if p, err := netip.ParsePrefix(n.String()); err == nil && p.Addr().Is4() {
				out = append(out, p.Masked())
			}
		}
	}
	return out
}

// KeepStorageGB is min(20 GB, 20% of the filesystem that holds path), at least 1.
func KeepStorageGB(path string) int {
	for path != "" && path != "/" {
		if _, err := os.Stat(path); err == nil {
			break
		}
		path = filepath.Dir(path)
	}
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 20
	}
	return KeepStorageForTotal(uint64(st.Blocks) * uint64(st.Bsize))
}

// KeepStorageForTotal is KeepStorageGB for a filesystem of total bytes that is not this machine's:
// the Docker of another server must be sized by its own disk, not by the panel's.
func KeepStorageForTotal(total uint64) int {
	return min(20, max(1, int(total/(1<<30)/5)))
}

// ---- applying ----

// DaemonApply is one write of daemon.json.
type DaemonApply struct {
	Path    string // daemon.json; "" = DefaultDaemonPath
	Dockerd string // dockerd binary used to validate; "" = look it up in PATH
	Log     io.Writer
	Now     func() time.Time
}

func (a DaemonApply) path() string {
	if a.Path == "" {
		return DefaultDaemonPath
	}
	return a.Path
}

// Read returns the current daemon.json ("" content when the file does not exist).
func (a DaemonApply) Read() ([]byte, error) {
	b, err := os.ReadFile(a.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// Write validates merged with `dockerd --validate`, backs the previous file up as
// daemon.json.brpanel-<timestamp> and writes the new one (0644). A file that does not validate is
// never written.
func (a DaemonApply) Write(ctx context.Context, merged []byte) (backup string, err error) {
	log := a.Log
	if log == nil {
		log = io.Discard
	}
	p := a.path()
	dockerd := a.Dockerd
	if dockerd == "" {
		if dockerd, err = exec.LookPath("dockerd"); err != nil {
			return "", errors.New("dockerd não encontrado: não dá para validar o daemon.json antes de gravar")
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	tmp := p + ".brpanel-tmp"
	if err := os.WriteFile(tmp, merged, 0o600); err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	var out bytes.Buffer
	if err := execx.Run(ctx, io.MultiWriter(log, &out), dockerd, "--validate", "--config-file="+tmp); err != nil {
		// `dockerd --validate` exists since Docker 23.0: an older daemon did not refuse the file,
		// it does not know the flag.
		if strings.Contains(out.String(), "unknown flag") {
			return "", errors.New("este Docker é anterior ao 23 e não sabe validar o daemon.json (dockerd --validate), então o painel não o altera: atualize o Docker ou edite o arquivo à mão")
		}
		return "", fmt.Errorf("o Docker recusou a configuração (nada foi gravado): %w", err)
	}
	if old, err := os.ReadFile(p); err == nil {
		now := time.Now
		if a.Now != nil {
			now = a.Now
		}
		backup = p + ".brpanel-" + now().UTC().Format("20060102-150405")
		if err := os.WriteFile(backup, old, 0o600); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(tmp, merged, 0o644); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		return "", err
	}
	return backup, nil
}

// Reload sends SIGHUP to the Engine (`systemctl reload docker`).
func Reload(ctx context.Context, log io.Writer) error {
	return execx.Run(ctx, log, "systemctl", "reload", "docker")
}

// Restart restarts the Engine. With live-restore on, running containers survive.
func Restart(ctx context.Context, log io.Writer) error {
	return execx.Run(ctx, log, "systemctl", "restart", "docker")
}
