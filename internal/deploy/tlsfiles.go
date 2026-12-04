package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Certificate files for software that terminates TLS itself (a mail server, DockerSpec.TLSDir).
// The panel already obtains the Let's Encrypt certificate of the app's domain for its own Nginx;
// after every deploy and every renewal it copies fullchain.pem and privkey.pem into the app's
// mounted-files folder on the app's server (0600, owned by the image user, read-only in the
// container) and tells the app to reload.

// tlsPollEvery is how often the renewals are looked for (a hash compare, cheap).
const tlsPollEvery = 30 * time.Minute

// tlsNames are the two files the container sees inside DockerSpec.TLSDir.
var tlsNames = []string{"fullchain.pem", "privkey.pem"}

// TLSFile is where the panel keeps a certificate file of an app on the app's server. The agent
// accepts exactly these two names beside the numeric ids of the "file" mounts.
func (p Paths) TLSFile(app, name string) string { return filepath.Join(p.FilesDir(app), "tls-"+name) }

// tlsHashFile remembers (on the panel) the fingerprint of the files last delivered.
func (p Paths) tlsHashFile(app string) string { return filepath.Join(p.AppDir(app), "tls.sha256") }

// wantsTLS reports whether the app is a container app that asked for the certificate files.
func wantsTLS(a store.App) bool {
	return a.IsDocker() && a.Docker.TLSDir != "" && a.Domain != "" && !validate.IsAutoDomain(a.Domain)
}

// tlsMounts are the read-only binds of the certificate files into the container.
func (d *Deployer) tlsMounts(a store.App) []docker.Mount {
	var out []docker.Mount
	for _, n := range tlsNames {
		out = append(out, docker.Mount{Type: "bind", Source: d.Paths.TLSFile(a.Name, n), Target: path.Join(a.Docker.TLSDir, n), ReadOnly: true})
	}
	return out
}

// checkTLSDir validates the container folder again (it ends up in a container mount).
func checkTLSDir(dir string) error {
	if dir != path.Clean(dir) || !path.IsAbs(dir) {
		return fmt.Errorf("pasta do certificado inválida: %q", dir)
	}
	for _, n := range tlsNames {
		if err := validate.ContainerMount(path.Join(dir, n)); err != nil {
			return fmt.Errorf("pasta do certificado: %w", err)
		}
	}
	return nil
}

// prepareTLSMounts makes sure both files exist (empty until the certificate is issued: Docker
// would create a directory for a missing bind source) and returns the mounts.
func (d *Deployer) prepareTLSMounts(a store.App, owner string) ([]docker.Mount, error) {
	if !wantsTLS(a) {
		return nil, nil
	}
	if err := checkTLSDir(a.Docker.TLSDir); err != nil {
		return nil, err
	}
	srv := d.serverFor(a)
	st, err := storageOf(srv)
	if err != nil {
		return nil, err
	}
	uid, gid, hasOwner := parseOwner(owner)
	o := node.Owner{IDs: hasOwner, UID: uid, GID: gid}
	for _, n := range tlsNames {
		p := d.Paths.TLSFile(a.Name, n)
		if srv.Exists(p) {
			continue
		}
		if err := st.PrepareFile(p, "", o); err != nil {
			return nil, fmt.Errorf("arquivo do certificado %s: %w", n, err)
		}
	}
	return d.tlsMounts(a), nil
}

// syncTLS delivers the certificate of the app's domain to the app's server and, when the files
// changed (or force), asks the containers to reload. Without a certificate yet it only says so:
// the periodic check tries again. It reports whether new files were written.
func (d *Deployer) syncTLS(ctx context.Context, a store.App, dk *docker.Client, containerIDs []string, log io.Writer, force bool) (bool, error) {
	if !wantsTLS(a) {
		return false, nil
	}
	chain, key, err := d.nginx().CertFiles(a.Domain)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(log, "AVISO: o certificado de %s ainda não foi emitido; o painel entrega ao contêiner quando ele existir.\n", a.Domain)
			return false, nil
		}
		return false, err
	}
	sum := sha256.New()
	sum.Write(chain)
	sum.Write([]byte{0})
	sum.Write(key)
	fp := hex.EncodeToString(sum.Sum(nil))
	hashFile := d.Paths.tlsHashFile(a.Name)
	if old, err := readRegularFile(hashFile, maxStateBytes); err == nil && strings.TrimSpace(string(old)) == fp && !force {
		return false, nil
	}
	srv := d.serverFor(a)
	st, err := storageOf(srv)
	if err != nil {
		return false, err
	}
	rel, _ := d.Store.ActiveRelease(a.Name)
	uid, gid, hasOwner := parseOwner(rel.Owner)
	o := node.Owner{IDs: hasOwner, UID: uid, GID: gid}
	for n, content := range map[string][]byte{tlsNames[0]: chain, tlsNames[1]: key} {
		if err := st.PrepareFile(d.Paths.TLSFile(a.Name, n), string(content), o); err != nil {
			return false, fmt.Errorf("gravar %s no servidor %s: %w", n, onServer(a), err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(hashFile), 0o750); err == nil {
		_ = writeStateFile(hashFile, []byte(fp+"\n"), 0o600)
	}
	fmt.Fprintf(log, "certificado de %s entregue ao contêiner\n", a.Domain)
	if a.Docker.TLSReload == "hup" && dk != nil {
		for _, id := range containerIDs {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := dk.KillContainer(rctx, id, "HUP"); err != nil {
				fmt.Fprintf(log, "AVISO: não consegui avisar o contêiner do novo certificado (SIGHUP): %v\n", err)
			}
			cancel()
		}
	}
	return true, nil
}

// InternalURL is the address the panel itself uses to reach the app's own port (the one Nginx
// proxies to): loopback, or the private-network address of the server it runs on. Nothing is
// opened to the internet for it.
func (d *Deployer) InternalURL(a store.App) string {
	return "http://" + net.JoinHostPort(d.publishIP(a), strconv.Itoa(a.InstancePort(0)))
}

// CertReady reports whether the certificate of the app's domain has been issued.
func (d *Deployer) CertReady(a store.App) bool { return wantsTLS(a) && d.nginx().HasCert(a.Domain) }

// EnsureTLS delivers the certificate of the app's domain now (when it changed) and reports whether
// a certificate exists. It is what the mail setup calls before telling the server to use the files.
func (d *Deployer) EnsureTLS(ctx context.Context, a store.App) (bool, error) {
	if !wantsTLS(a) {
		return false, nil
	}
	if !d.nginx().HasCert(a.Domain) {
		return false, nil
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return false, err
	}
	list, _, err := d.activeContainers(ctx, dk, a.Name)
	if err != nil {
		return false, err
	}
	var ids []string
	for _, c := range list {
		if c.State == "running" {
			ids = append(ids, c.ID)
		}
	}
	if _, err := d.syncTLS(ctx, a, dk, ids, io.Discard, false); err != nil {
		return false, err
	}
	return true, nil
}

// RunTLSSync looks for renewed certificates of the apps that keep their own copy (a mail server)
// and delivers them, until ctx ends.
func (d *Deployer) RunTLSSync(ctx context.Context) {
	tick := time.NewTicker(tlsPollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d.syncAllTLS(ctx)
		}
	}
}

// syncAllTLS is one round of RunTLSSync.
func (d *Deployer) syncAllTLS(ctx context.Context) {
	for _, a := range d.Store.List() {
		if !wantsTLS(a) {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		dk, err := d.clientFor(cctx, a)
		var ids []string
		if err == nil {
			var list []docker.ContainerSummary
			if list, _, err = d.activeContainers(cctx, dk, a.Name); err == nil {
				for _, c := range list {
					if c.State == "running" {
						ids = append(ids, c.ID)
					}
				}
			}
		}
		if err != nil {
			cancel()
			continue // the server or its Docker is unreachable: nothing is concluded, try next time
		}
		var log strings.Builder
		changed, err := d.syncTLS(cctx, a, dk, ids, &log, false)
		cancel()
		switch {
		case err != nil:
			d.Store.AddEvent("app", a.Name, "Certificado do contêiner: "+err.Error())
		case changed:
			d.Store.AddEvent("app", a.Name, "Certificado renovado entregue ao contêiner")
		}
	}
}
