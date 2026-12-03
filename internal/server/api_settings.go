package server

import (
	"net/http"

	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/settings"
)

// GET /api/v1/settings feeds the new Settings screens. It is read-only and carries no secret:
// keys, tokens, the PEM and the password hash only show up as has_* flags, and the non-secret
// fields come back with their current values so the screen can post them again unchanged
// (POST /settings rewrites every field it reads).

type settingsView struct {
	User      string `json:"user"`
	PanelURL  string `json:"panel_url"` // what `brpanel login` needs: https://domain when there is one, else the address in use
	HasDomain bool   `json:"has_domain"`

	PanelDomain  string `json:"panel_domain"`
	AcmeEmail    string `json:"acme_email"`
	PublicIP     string `json:"public_ip"`
	DetectedIP   string `json:"detected_ip"` // what the panel uses when public_ip is empty
	AppUser      string `json:"app_user"`
	DBUser       string `json:"db_user"`
	NodeVersion  string `json:"node_version"`
	NginxDir     string `json:"nginx_dir"`
	AcmeRoot     string `json:"acme_root"`
	CertDir      string `json:"cert_dir"`
	UnitDir      string `json:"unit_dir"`
	ClusterPort  string `json:"cluster_port"`
	ClusterPortN int    `json:"cluster_port_default"`
	WGPort       string `json:"wg_port"`
	WGPortN      int    `json:"wg_port_default"`
	WGMode       string `json:"wg_mode"`     // "star" (default) or "mesh"
	WGFirewall   string `json:"wg_firewall"` // "on" (default) or "off"

	Cloudflare struct {
		HasToken bool   `json:"has_token"`
		Email    string `json:"email"`
	} `json:"cloudflare"`
	AI struct {
		Format  string `json:"format"`
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
		HasKey  bool   `json:"has_key"`
	} `json:"ai"`
	GitHub struct {
		AppID            string `json:"app_id"`
		HasKey           bool   `json:"has_key"`
		HasWebhookSecret bool   `json:"has_webhook_secret"`
		AppEnabled       bool   `json:"app_enabled"`
		WebhookEnabled   bool   `json:"webhook_enabled"`
		InstallURL       string `json:"install_url,omitempty"`
	} `json:"github"`

	Checks []checkView `json:"checks"`
	Notify struct {
		Kinds  []string       `json:"kinds"`
		Topics []topicOptView `json:"topics"`
	} `json:"notify"`
}

type checkView struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Optional bool   `json:"optional"`
	Hint     string `json:"hint"`
}

type topicOptView struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Default bool   `json:"default"`
}

func (s *Server) settingsView(r *http.Request) settingsView {
	set := s.settings()
	v := settingsView{
		User: set.AdminUser, PanelDomain: set.PanelDomain, HasDomain: set.PanelDomain != "", AcmeEmail: set.AcmeEmail, PublicIP: set.PublicIP, DetectedIP: s.publicIP(),
		AppUser: set.AppUser, DBUser: set.DBUser, NodeVersion: set.NodeVersion, NginxDir: set.NginxDir, AcmeRoot: set.AcmeRoot, CertDir: set.CertDir, UnitDir: set.UnitDir,
		ClusterPort: set.ClusterPort, ClusterPortN: settings.DefaultClusterPort,
		WGPort: set.WGPort, WGPortN: settings.DefaultWGPort, WGMode: set.WGModeN(), WGFirewall: map[bool]string{true: "on", false: "off"}[set.WGFirewallOn()],
	}
	if set.PanelDomain != "" {
		v.PanelURL = "https://" + set.PanelDomain
	} else {
		v.PanelURL = "http://" + r.Host
	}
	v.Cloudflare.HasToken, v.Cloudflare.Email = set.CloudflareToken != "", set.CloudflareEmail
	v.AI.Format, v.AI.BaseURL, v.AI.Model, v.AI.HasKey = set.AIFormat, set.AIBaseURL, set.AIModel, set.AIKey != ""
	v.GitHub.AppID, v.GitHub.HasKey, v.GitHub.HasWebhookSecret = set.GitHubAppID, set.GitHubKey != "", set.GitHubWebhookSecret != ""
	v.GitHub.AppEnabled, v.GitHub.WebhookEnabled = v.GitHub.HasKey, v.GitHub.HasWebhookSecret
	if set.GitHubAppSlug != "" {
		v.GitHub.InstallURL = "https://github.com/apps/" + set.GitHubAppSlug + "/installations/new"
	}
	v.Checks = []checkView{}
	for _, c := range settings.CheckSystem() {
		v.Checks = append(v.Checks, checkView{Name: c.Name, OK: c.OK, Optional: c.Optional, Hint: c.Hint})
	}
	v.Notify.Kinds = notify.Kinds
	v.Notify.Topics = []topicOptView{}
	for _, t := range topicOptions() {
		v.Notify.Topics = append(v.Notify.Topics, topicOptView{ID: t.ID, Label: t.Label, Default: t.Default})
	}
	return v
}

func (s *Server) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.settingsView(r))
}
