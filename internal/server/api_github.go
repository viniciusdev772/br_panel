package server

import (
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/deploy"
)

// GET /api/v1/github feeds Configurações > GitHub of the new interface: the same state the classic
// /github page computes, as JSON and without secrets (no key, no webhook secret). The actions are
// the existing POST /github/domain and /github/publish; the last step (the manifest form that goes
// to github.com) is the minimal Go page GET /github/app/new, because it needs a CSP that allows
// that one form target.

type githubView struct {
	WebhookEnabled bool   `json:"webhook_enabled"`
	AppEnabled     bool   `json:"app_enabled"`
	WebhookURL     string `json:"webhook_url"`
	HasCloudflare  bool   `json:"has_cloudflare"`
	PanelDomain    string `json:"panel_domain"`
	PanelReady     bool   `json:"panel_ready"`     // domain set and certificate issued
	OnPanelDomain  bool   `json:"on_panel_domain"` // the browser is already on the panel domain
	NeedEmail      bool   `json:"need_email"`
	Publishing     bool   `json:"publishing"`
	PublishError   string `json:"publish_error,omitempty"`
	InstallURL     string `json:"install_url,omitempty"`
	// SettingsURL is where the screen continues once it must run on the panel domain.
	SettingsURL string `json:"settings_url,omitempty"`
}

func (s *Server) handleAPIGitHub(w http.ResponseWriter, r *http.Request) {
	set := s.settings()
	scheme, host := "http", r.Host
	if set.PanelDomain != "" {
		scheme, host = "https", set.PanelDomain
	} else if auth.IsHTTPS(r) { // X-Forwarded-Proto only counts from the local Nginx
		scheme = "https"
	}
	v := githubView{
		WebhookEnabled: set.GitHubWebhookSecret != "",
		AppEnabled:     set.GitHubKey != "",
		WebhookURL:     scheme + "://" + host + "/webhooks/github",
		HasCloudflare:  set.CloudflareToken != "",
		PanelDomain:    set.PanelDomain,
		PanelReady:     set.PanelDomain != "" && deploy.NginxFromSettings(set).HasCert(set.PanelDomain),
		OnPanelDomain:  set.PanelDomain != "" && strings.EqualFold(hostOnly(r.Host), set.PanelDomain),
		NeedEmail:      set.AcmeEmail == "",
	}
	s.pubMu.Lock()
	v.Publishing, v.PublishError = s.pubRunning, s.pubErr
	s.pubMu.Unlock()
	if set.GitHubAppSlug != "" {
		v.InstallURL = "https://github.com/apps/" + set.GitHubAppSlug + "/installations/new"
	}
	if set.PanelDomain != "" {
		v.SettingsURL = "https://" + set.PanelDomain + "/app/settings/github/"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, v)
}
