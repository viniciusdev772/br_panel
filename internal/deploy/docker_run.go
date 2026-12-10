package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// Labels every panel-created container carries. Ownership is read from these; which release is
// the active one always comes from SQLite, never from a label.
const (
	labelManaged  = "brpanel.managed"
	labelKind     = "brpanel.kind"
	labelApp      = "brpanel.app"
	labelRelease  = "brpanel.release"
	labelInstance = "brpanel.instance"
	labelHostPort = "brpanel.hostport"
)

// defaultStopTimeout is how long a container gets after SIGTERM when the app does not say.
const defaultStopTimeout = 30

// containerName is the name of instance k of a release: brp-<app>-r<seq>-<k>.
func containerName(app string, seq, k int) string { return fmt.Sprintf("brp-%s-r%d-%d", app, seq, k) }

// releaseImage splits the tag of a release image into the repository and the tag part
// (brpanel/<app> and r<seq>).
func releaseImage(app string, seq int) (repo, tag string) {
	return "brpanel/" + app, "r" + strconv.Itoa(seq)
}

// appNetwork is the per-app bridge network.
func appNetwork(app string) string { return "brpanel-app-" + app }

// presetCaps is what the `standard` hardening adds back after dropping ALL: what the official
// postgres/nginx/redis/mysql/apache entrypoints need to chown, switch user, bind below 1024 and
// signal children of other users.
var presetCaps = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID", "KILL", "NET_BIND_SERVICE"}

// capsFor returns the capabilities to add and to drop for the app's hardening preset plus the
// extras it declared (already limited to validate.AllowedCaps when saved, checked again here).
func capsFor(spec store.DockerSpec) (add, drop []string, err error) {
	extra, err := validate.Caps(spec.CapAdd)
	if err != nil {
		return nil, nil, err
	}
	switch spec.Hardening {
	case "permissive":
		return extra, nil, nil
	case "strict":
		add, drop = nil, []string{"ALL"}
	default: // standard
		add, drop = slices.Clone(presetCaps), []string{"ALL"}
	}
	for _, c := range extra {
		if !slices.Contains(add, c) {
			add = append(add, c)
		}
	}
	return add, drop, nil
}

// deviceGroups is the group the container user joins to open /dev/kvm: the group that owns the
// device on the app's server (usually "kvm", mode 0660). Docker creates the device inside the
// container with the host's owner and mode, so a non-root emulator needs that group rather than a
// chown (which would need sudo, refused by no-new-privileges). Unknown or root-owned: none.
func (d *Deployer) deviceGroups(a store.App, devices []string) []string {
	if !slices.Contains(devices, "/dev/kvm") || d.serverFor(a) == nil {
		return nil
	}
	v := d.serverFor(a).Host(d.DataDir).Virt
	if v == nil || v.KVMGroup <= 0 {
		return nil
	}
	return []string{strconv.Itoa(v.KVMGroup)}
}

// containerSpec is the create request of instance k of a release: hardened defaults (3.15 of the
// design), the limits of the app, labels, the per-app network and the loopback-only port.
func (d *Deployer) containerSpec(a store.App, art artifact, rel store.Release, k, hostPort int, env []string, mounts []docker.Mount) (docker.ContainerSpec, error) {
	sp := a.Docker
	add, drop, err := capsFor(sp)
	if err != nil {
		return docker.ContainerSpec{}, err
	}
	// Checked again: the row may predate a rule change, and a device reaches the host's kernel.
	devices, err := validate.Devices(sp.Devices)
	if err == nil {
		err = validate.ShmMB(sp.ShmMB)
	}
	if err != nil {
		return docker.ContainerSpec{}, err
	}
	var cmd []string
	if strings.TrimSpace(sp.Command) != "" {
		if cmd, err = validate.CommandWords(sp.Command); err != nil {
			return docker.ContainerSpec{}, err
		}
	}
	pids := int64(sp.PidsLimit)
	if pids <= 0 {
		pids = int64(d.Settings().DockerPidsLimitN())
	}
	stop := sp.StopTimeout
	if stop <= 0 {
		stop = defaultStopTimeout
	}
	labels := map[string]string{
		labelManaged: "1", labelKind: "app", labelApp: a.Name,
		labelRelease: strconv.Itoa(rel.Seq), labelInstance: strconv.Itoa(k),
	}
	spec := docker.ContainerSpec{
		Name: containerName(a.Name, rel.Seq, k), Image: art.Image, Cmd: cmd, Env: env, User: sp.User, Labels: labels,
		Restart: "unless-stopped", StopTimeout: &stop, PidsLimit: &pids,
		Memory: int64(a.MemoryMB) << 20, NanoCPUs: int64(a.CPUPercent) * 10_000_000,
		CapAdd: add, CapDrop: drop, SecurityOpt: []string{"no-new-privileges:true"}, Init: true,
		Devices: devices, ShmSize: int64(sp.ShmMB) << 20, GroupAdd: d.deviceGroups(a, devices),
		// No explicit ulimit: the daemon default (daemon.json default-ulimits, 65536 once the panel merged
		// it) applies; forcing a value fails on hosts whose limits cannot be raised (LXC, OpenVZ).
		ReadOnly: sp.ReadOnly, Mounts: mounts,
		LogType: "local", LogOpts: map[string]string{"max-size": "10m", "max-file": "3"},
		Network: appNetwork(a.Name), Aliases: []string{a.Name},
	}
	if sp.ReadOnly {
		spec.Tmpfs = map[string]string{"/tmp": "rw,nosuid,size=64m"}
	}
	if sp.ContainerPort > 0 {
		for _, ip := range d.publishIPs(a) {
			spec.Publish = append(spec.Publish, docker.PortBinding{HostIP: ip, HostPort: hostPort, ContainerPort: sp.ContainerPort})
		}
		spec.Labels[labelHostPort] = strconv.Itoa(hostPort)
	}
	// Opt-in raw TCP/UDP ports (instance 0 only: a fixed host port has one owner).
	spec.Publish = append(spec.Publish, d.publishBindingsFor(a, k)...)
	return spec, nil
}

// dockerEnv is the environment of a container: the app's variables with ${{db.VAR}} resolved for
// a container, then PORT and HOST (the port is the one INSIDE the container; the host side is
// the panel's business) and the VOLUME_<NAME> paths. There is no HOME: the image decides.
func dockerEnv(a store.App, dbc dbContext, volumeEnv [][2]string) ([]string, error) {
	kv, err := validate.ParseEnv(a.Env)
	if err != nil {
		return nil, err
	}
	var env []string
	own := map[string]bool{}
	for _, p := range kv {
		v, _ := dbc.Resolve(p[1])
		env = append(env, p[0]+"="+v)
		own[p[0]] = true
	}
	// PORT is the panel's (Docker keeps the last one given): the routing goes to that port. HOST
	// set by the app wins: some images read it as something else (dockurr/windows takes it as the
	// computer name and stops on "0.0.0.0").
	if a.Docker.ContainerPort > 0 {
		env = append(env, "PORT="+strconv.Itoa(a.Docker.ContainerPort))
	}
	if !own["HOST"] {
		env = append(env, "HOST=0.0.0.0")
	}
	for _, p := range volumeEnv {
		env = append(env, p[0]+"="+p[1])
	}
	return env, nil
}

// parseOwner reads "uid:gid".
func parseOwner(s string) (uid, gid int, ok bool) {
	u, g, found := strings.Cut(s, ":")
	if !found {
		return 0, 0, false
	}
	uid, e1 := strconv.Atoi(u)
	gid, e2 := strconv.Atoi(g)
	return uid, gid, e1 == nil && e2 == nil && uid >= 0 && gid >= 0
}

var idNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)

// resolveOwner finds the numeric "uid:gid" the container's process runs as, so volumes can be
// handed to it: the app's own User, else the image's. A user given by name is looked up with a
// throw-away container of the very image (`id -u NAME`), because the name means nothing on the
// host. An image without `id`, or no user at all, leaves the volumes to root.
func (d *Deployer) resolveOwner(ctx context.Context, dk *docker.Client, a store.App, image string, imgUser string, log io.Writer) string {
	user := strings.TrimSpace(a.Docker.User)
	if user == "" {
		user = strings.TrimSpace(imgUser)
	}
	if user == "" {
		return "0:0"
	}
	u, g, _ := strings.Cut(user, ":")
	uid, uerr := strconv.Atoi(u)
	gid, gerr := strconv.Atoi(g)
	if uerr == nil && gerr == nil {
		return fmt.Sprintf("%d:%d", uid, gid)
	}
	resolve := func(flag, name string) (int, error) {
		if !idNameRe.MatchString(name) {
			return 0, fmt.Errorf("nome de usuário inválido: %q", name)
		}
		return d.idInImage(ctx, dk, image, flag, name)
	}
	if uerr != nil {
		if uid, uerr = resolve("-u", u); uerr != nil {
			fmt.Fprintf(log, "AVISO: não consegui descobrir o uid de %q na imagem (%v); as pastas de armazenamento ficam com o dono root.\n", u, uerr)
			return "0:0"
		}
	}
	if g == "" {
		gid, gerr = resolve("-g", u)
	} else if gerr != nil {
		gid, gerr = resolve("-g", g)
	}
	if gerr != nil {
		gid = uid
	}
	return fmt.Sprintf("%d:%d", uid, gid)
}

// idInImage runs `id <flag> <name>` in a throw-away container of the image: no network, no
// capabilities, removed afterwards.
func (d *Deployer) idInImage(ctx context.Context, dk *docker.Client, image, flag, name string) (int, error) {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	created, err := dk.CreateContainer(cctx, docker.ContainerSpec{
		Name: "brp-id-" + hex.EncodeToString(rnd[:]), Image: image, Entrypoint: []string{"id"}, Cmd: []string{flag, name},
		Network: "none", CapDrop: []string{"ALL"}, Labels: map[string]string{labelManaged: "1", labelKind: "tmp"},
	})
	if err != nil {
		return 0, err
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer rcancel()
		_ = dk.RemoveContainer(rctx, created.ID, true, true)
	}()
	if err := dk.StartContainer(cctx, created.ID); err != nil {
		return 0, err
	}
	code, err := dk.WaitContainer(cctx, created.ID, "not-running")
	if err != nil {
		return 0, err
	}
	lines, err := dk.Logs(cctx, created.ID, docker.LogOpts{Tail: 5})
	if err != nil {
		return 0, err
	}
	var out []string
	for _, l := range lines {
		if l.Stream == "stdout" {
			out = append(out, strings.TrimSpace(l.Text))
		}
	}
	if code != 0 || len(out) == 0 {
		return 0, errors.New("a imagem não tem o comando id ou não conhece esse usuário")
	}
	n, err := strconv.Atoi(out[len(out)-1])
	if err != nil || n < 0 {
		return 0, errors.New("resposta inesperada do comando id")
	}
	return n, nil
}

// dockerMounts is what the app's storage contributes to a container.
type dockerMounts struct {
	Mounts []docker.Mount
	Env    [][2]string // VOLUME_<NAME> = container path
}

// prepareDockerMounts creates the host side of the app's storage and says what to mount where
// inside the container. It is not prepareMounts with a flag: the host rules refuse targets like
// /etc that are legitimate in a container, and the target must never be created on the host.
// Only the SOURCE is created (volume folders, files), owned by the image user's numeric ids;
// a bind source is checked against the deny list of validate.DockerBindSource.
func (d *Deployer) prepareDockerMounts(ctx context.Context, a store.App, owner string) (dockerMounts, error) {
	if a.Remote() {
		return d.prepareDockerMountsRemote(a, owner)
	}
	var out dockerMounts
	uid, gid, hasOwner := parseOwner(owner)
	for _, mo := range d.Store.ListMounts(a.Name) {
		if err := validate.ContainerMount(mo.Target); err != nil {
			return out, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
		}
		var source string
		switch mo.Kind {
		case store.MountVolume:
			source = d.Paths.VolumeDir(a.Name, mo.Name)
			if err := os.MkdirAll(source, 0o750); err != nil {
				return out, err
			}
			if err := os.Chmod(d.Paths.VolumesDir(a.Name), 0o711); err != nil {
				return out, err
			}
			if hasOwner && (uid != 0 || gid != 0) {
				if err := volume.ChownTreeIDs(source, uid, gid); err != nil {
					return out, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
				}
			}
		case store.MountBind:
			if err := validate.DockerBindSource(mo.Source, d.DataDir); err != nil {
				return out, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
			}
			fi, err := os.Stat(mo.Source)
			if err != nil {
				return out, fmt.Errorf("a pasta %q da montagem %q não existe", mo.Source, mo.Name)
			}
			if !fi.IsDir() {
				return out, fmt.Errorf("%q não é uma pasta", mo.Source)
			}
			source = mo.Source
		case store.MountFile:
			source = d.Paths.FileMount(a.Name, mo.ID)
			if err := writeFile(source, mo.Content, 0o600); err != nil {
				return out, err
			}
			if hasOwner && (uid != 0 || gid != 0) {
				if err := os.Chown(source, uid, gid); err != nil {
					return out, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
				}
			}
		default:
			return out, fmt.Errorf("armazenamento %q: tipo desconhecido", mo.Name)
		}
		out.Mounts = append(out.Mounts, docker.Mount{Type: "bind", Source: source, Target: mo.Target, ReadOnly: mo.Kind == store.MountFile})
		out.Env = append(out.Env, [2]string{validate.MountEnvName(mo.Name), mo.Target})
	}
	tls, err := d.prepareTLSMounts(a, owner)
	if err != nil {
		return out, err
	}
	out.Mounts = append(out.Mounts, tls...)
	_ = ctx
	return out, nil
}
