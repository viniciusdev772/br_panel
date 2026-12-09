package deploy

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Defaults of the maintenance page when the admin leaves the texts empty.
const (
	defaultMaintTitle = "Em manutenção"
	defaultMaintText  = "Voltamos em instantes."
)

// siteApplyTimeout bounds a certificate round (DNS wait and certbot, one domain after another).
const siteApplyTimeout = 20 * time.Minute

// applyWeb copies the saved Nginx options of an app into the vhost description.
func applyWeb(site *nginx.Site, w store.Web) {
	if w.MaxBodyMB > 0 {
		site.MaxBody = fmt.Sprintf("%dm", w.MaxBodyMB)
	}
	site.ReadTimeout = w.ReadTimeout
	for _, x := range w.Domains {
		e := nginx.Extra{Domain: x.Name, To: x.To, Permanent: x.Permanent}
		if x.Port > 0 && x.To == "" {
			e.Upstream = fmt.Sprintf("127.0.0.1:%d", x.Port)
		}
		site.Extras = append(site.Extras, e)
	}
	for _, u := range w.Users {
		site.Users = append(site.Users, u.Name+":"+u.Hash)
	}
	if w.Maintenance {
		m := &nginx.Maintenance{Title: w.MaintTitle, Text: w.MaintText}
		if m.Title == "" {
			m.Title = defaultMaintTitle
		}
		if m.Text == "" {
			m.Text = defaultMaintText
		}
		site.Maintenance = m
	}
}

// publishSite points the DNS of every domain of the app at the edge server, publishes the vhost
// there and asks for any missing certificates. When Edge == "node" the edge is the app's own
// remote server; otherwise it is this panel server (and any old vhost on the remote server is
// removed so switching back to "panel" leaves a single owner).
func (d *Deployer) publishSite(ctx context.Context, log io.Writer, a store.App) error {
	if a.EdgeOnNode() {
		return d.publishRemoteEdge(ctx, log, a)
	}
	d.ensureDNS(ctx, log, a.Domain)
	for _, x := range a.Web.Domains {
		d.ensureDNS(ctx, log, x.Name)
	}
	if err := d.nginx().Ensure(ctx, log, d.site(a)); err != nil {
		return err
	}
	if a.Remote() {
		d.removeRemoteEdge(ctx, log, a)
	}
	return nil
}

// ApplySite puts the saved site options of the app into nginx without a deploy. It reports whether
// anything was applied: an app without a domain, or never published, picks them up on its next
// deploy.
//
// Without withCerts only the vhost is rewritten and nginx reloaded, which takes a moment. With it,
// new domains also get their certificates; that waits for DNS and can take minutes, so it runs in
// the background and writes to the app's log.
func (d *Deployer) ApplySite(a store.App, withCerts bool) (bool, error) {
	if a.Domain == "" {
		return false, nil
	}
	if a.EdgeOnNode() {
		if a.Status != store.StatusDeployed {
			return false, nil
		}
	} else if !d.nginx().Published(a.Name) {
		return false, nil
	}
	if !withCerts {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return true, d.reloadSite(ctx, io.Discard, a)
	}
	go func() {
		log := io.Writer(io.Discard)
		if f, err := os.OpenFile(d.Paths.LogFile(a.Name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
			defer f.Close()
			log = f
		}
		ctx, cancel := context.WithTimeout(context.Background(), siteApplyTimeout)
		defer cancel()
		fmt.Fprintf(log, "\n== domínios e acesso: aplicando em %s ==\n", time.Now().Format(time.RFC3339))
		if err := d.publishSite(ctx, log, a); err != nil {
			fmt.Fprintf(log, "FALHOU: %v\n", err)
			return
		}
		fmt.Fprintln(log, "concluído")
	}()
	return true, nil
}
