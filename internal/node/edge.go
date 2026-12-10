package node

import (
	"context"
	"fmt"
	"io"

	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Edge is a Node that can publish domains with its own Nginx and issue Let's Encrypt certificates
// for them (docs/adr/0011). It is a separate interface so servers without a public edge (and test
// doubles) need not implement it.
type Edge interface {
	NginxApply(ctx context.Context, log io.Writer, site nginx.Site) error
	NginxRemove(ctx context.Context, log io.Writer, key string) error
	NginxCert(ctx context.Context, log io.Writer, domain, email string) (issued bool, err error)
	NginxStatus(ctx context.Context, domain string) (NginxStatus, error)
}

// NginxApply implements Edge on this machine using the standard Nginx paths.
func (Local) NginxApply(ctx context.Context, log io.Writer, site nginx.Site) error {
	return nginx.DefaultManager().Apply(ctx, log, site)
}

// NginxRemove implements Edge on this machine.
func (Local) NginxRemove(ctx context.Context, log io.Writer, key string) error {
	return nginx.DefaultManager().Remove(ctx, log, key)
}

// NginxCert implements Edge on this machine: issues a Let's Encrypt certificate via certbot
// webroot for domain using email.
func (Local) NginxCert(ctx context.Context, log io.Writer, domain, email string) (bool, error) {
	m := nginx.DefaultManager()
	m.Email = email
	return m.IssueCert(ctx, log, domain)
}

// NginxStatus implements Edge on this machine.
// A package left half-configured by a failed install counts as missing, so the next deploy
// installs it again (InstallPackages finishes it).
func (Local) NginxStatus(ctx context.Context, domain string) (NginxStatus, error) {
	if domain != "" {
		if err := validate.Domain(domain); err != nil {
			return NginxStatus{}, err
		}
	}
	_, ngErr := lookPath("nginx")
	_, cbErr := lookPath("certbot")
	st := NginxStatus{Nginx: ngErr == nil && !nginxBroken(ctx), Certbot: cbErr == nil}
	if domain != "" {
		st.HasCert = nginx.DefaultManager().HasCert(domain)
	}
	return st, nil
}

// NginxApply implements Edge by sending the site to the remote agent.
func (r *Remote) NginxApply(ctx context.Context, log io.Writer, site nginx.Site) error {
	fmt.Fprintf(log, "$ nginx apply %s   (servidor %s)\n", site.Domain, r.name)
	var rep Reply
	if err := r.call(ctx, PathNginxApply, NginxApplyReq{Site: site}, &rep); err != nil {
		return err
	}
	_, _ = io.WriteString(log, rep.Out)
	return replyErr(rep)
}

// NginxRemove implements Edge by removing the vhost of key on the remote agent.
func (r *Remote) NginxRemove(ctx context.Context, log io.Writer, key string) error {
	var rep Reply
	if err := r.call(ctx, PathNginxRemove, NginxRemoveReq{Key: key}, &rep); err != nil {
		return err
	}
	_, _ = io.WriteString(log, rep.Out)
	return replyErr(rep)
}

// NginxCert implements Edge by requesting a webroot certificate on the remote agent.
func (r *Remote) NginxCert(ctx context.Context, log io.Writer, domain, email string) (bool, error) {
	fmt.Fprintf(log, "$ certbot webroot %s   (servidor %s)\n", domain, r.name)
	var rep Reply
	if err := r.call(ctx, PathNginxCert, NginxCertReq{Domain: domain, Email: email}, &rep); err != nil {
		return false, err
	}
	_, _ = io.WriteString(log, rep.Out)
	return rep.OK, replyErr(rep)
}

// NginxStatus implements Edge by asking the remote agent whether nginx and certbot are installed.
func (r *Remote) NginxStatus(ctx context.Context, domain string) (NginxStatus, error) {
	var st NginxStatus
	if err := r.call(ctx, PathNginxStatus, NginxStatusReq{Domain: domain}, &st); err != nil {
		return NginxStatus{}, err
	}
	return st, nil
}
