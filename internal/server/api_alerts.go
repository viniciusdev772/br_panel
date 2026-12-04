package server

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/alerts"
	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// startAlerts creates the default rules once, feeds panel events (OOM) to the alert rules and,
// when a metrics source is wired (s.alertSource), runs the evaluator every 30 seconds.
func (s *Server) startAlerts(ctx context.Context) {
	if err := alerts.EnsureDefaults(s.store); err != nil {
		log.Printf("alertas: criando regras padrão: %v", err)
	}
	if s.alertSource == nil {
		s.alertSource = alertSource{s}
	}
	ev := &alerts.Evaluator{Store: s.store, Source: s.alertSource, Certs: certLister{s}, Send: s.sendAlert,
		BaseURL: func() string {
			if d := s.settings().PanelDomain; d != "" {
				return "https://" + d
			}
			return ""
		}}
	s.alertEval = ev
	s.store.Subscribe(ev.OnEvent)
	if s.alertSource != nil {
		go ev.Run(ctx)
	}
}

// sendAlert delivers an alert message to the chosen channels (all enabled ones when ids is empty).
// The channels' topic and app filters are not applied: they describe deploy-style events, and the
// rule already says who hears about it. It fails only when no channel took the message.
func (s *Server) sendAlert(ctx context.Context, ids []int64, ev notify.Event) error {
	var sentOK, tried int
	var last error
	for _, c := range s.store.ListNotifyChannels() {
		if !c.Enabled || c.Broken || (len(ids) > 0 && !slices.Contains(ids, c.ID)) {
			continue
		}
		tried++
		cctx, cancel := context.WithTimeout(ctx, notifyTimeout)
		err := notify.Send(cctx, channelOf(c), ev)
		cancel()
		if err != nil {
			log.Printf("alerta no canal %q (%s): %v", c.Name, c.Kind, err)
			last = err
			continue
		}
		sentOK++
	}
	if tried > 0 && sentOK == 0 {
		return last
	}
	return nil
}

// certLister reads the end date of the Let's Encrypt certificate of each app domain.
type certLister struct{ s *Server }

func (c certLister) Expiries(context.Context) ([]alerts.CertExpiry, error) {
	dir := c.s.settings().CertDir
	var out []alerts.CertExpiry
	for _, a := range c.s.store.List() {
		if a.Domain == "" || validate.Domain(a.Domain) != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, a.Domain, "fullchain.pem"))
		if err != nil {
			continue
		}
		blk, _ := pem.Decode(raw)
		if blk == nil {
			continue
		}
		cert, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			continue
		}
		out = append(out, alerts.CertExpiry{Domain: a.Domain, App: a.Name, NotAfter: cert.NotAfter})
	}
	return out, nil
}

type alertChannelView struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// handleAPIAlerts: GET /api/v1/alerts -> {active, history}.
func (s *Server) handleAPIAlerts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"active": s.store.OpenAlerts(), "history": s.store.AlertHistory(100)})
}

// handleAPIAlertRules: GET /api/v1/alerts/rules -> {rules, channels}. The channels are only the
// ones a rule may be sent to (id, name, kind): no address, no token.
func (s *Server) handleAPIAlertRules(w http.ResponseWriter, r *http.Request) {
	ch := []alertChannelView{}
	for _, c := range s.store.ListNotifyChannels() {
		ch = append(ch, alertChannelView{ID: c.ID, Name: c.Name, Kind: c.Kind})
	}
	writeJSON(w, map[string]any{"rules": s.store.ListAlertRules(), "channels": ch})
}

// alertBack reports the outcome the way the other form handlers do: a redirect with ?msg=. The
// CLI reads it directly, and the interface's JSON layer turns it into {ok, message|error}
// (messages starting with "Não ", "Falha"… count as errors).
func alertBack(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/alerts?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func formHas(r *http.Request, k string) bool { _, ok := r.PostForm[k]; return ok }

// handleAlertRuleSave creates a rule, or edits the one named by "id": on an edit only the posted
// fields change.
func (s *Server) handleAlertRuleSave(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	var rule store.AlertRule
	edit := false
	if idStr := strings.TrimSpace(r.PostFormValue("id")); idStr != "" {
		id, err := strconv.ParseInt(idStr, 10, 64)
		cur, ok := store.AlertRule{}, false
		if err == nil {
			cur, ok = s.store.GetAlertRule(id)
		}
		if !ok {
			alertBack(w, r, "Não existe essa regra.")
			return
		}
		rule, edit = cur, true
	} else {
		rule = store.AlertRule{Op: ">", Severity: "warn", TargetKind: "host", Kind: alerts.KindThreshold, Enabled: true}
	}
	str := func(k string, dst *string) {
		if formHas(r, k) {
			*dst = strings.TrimSpace(r.PostFormValue(k))
		}
	}
	str("name", &rule.Name)
	str("kind", &rule.Kind)
	str("target_kind", &rule.TargetKind)
	str("target", &rule.Target)
	str("metric", &rule.Metric)
	str("label", &rule.Label)
	str("op", &rule.Op)
	str("severity", &rule.Severity)
	var err error
	if formHas(r, "threshold") {
		if rule.Threshold, err = strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(r.PostFormValue("threshold")), ",", "."), 64); err != nil {
			alertBack(w, r, "Não salvo: o limite precisa ser um número.")
			return
		}
	}
	if formHas(r, "for_seconds") {
		if rule.ForSeconds, err = strconv.Atoi(strings.TrimSpace(r.PostFormValue("for_seconds"))); err != nil {
			alertBack(w, r, "Não salvo: a duração precisa ser um número de segundos.")
			return
		}
	}
	if formHas(r, "channels") {
		rule.Channels = []int64{}
		for _, p := range listField(r, "channels") {
			id, perr := strconv.ParseInt(p, 10, 64)
			if perr != nil {
				alertBack(w, r, "Não salvo: canal inválido: "+p)
				return
			}
			rule.Channels = append(rule.Channels, id)
		}
	}
	if formHas(r, "enabled") {
		v := strings.ToLower(strings.TrimSpace(r.PostFormValue("enabled")))
		rule.Enabled = v == "on" || v == "true" || v == "1"
	}
	exists := func(id int64) bool { _, ok := s.store.GetNotifyChannel(id); return ok }
	if err = alerts.ValidateRule(&rule, exists); err == nil && !edit && len(s.store.ListAlertRules()) >= store.MaxAlertRules {
		err = errors.New("o limite é de " + strconv.Itoa(store.MaxAlertRules) + " regras")
	}
	if err != nil {
		alertBack(w, r, "Não salvo: "+err.Error())
		return
	}
	if edit {
		err = s.store.UpdateAlertRule(rule)
	} else {
		_, err = s.store.AddAlertRule(rule)
	}
	if err != nil {
		alertBack(w, r, "Falha ao salvar a regra: "+err.Error())
		return
	}
	alertBack(w, r, "Regra salva.")
}

// handleAlertRuleAction: delete or toggle (on/off) one rule.
func (s *Server) handleAlertRuleAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rule, ok := store.AlertRule{}, false
	if err == nil {
		rule, ok = s.store.GetAlertRule(id)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch r.PathValue("action") {
	case "delete":
		if err := s.store.DeleteAlertRule(id); err != nil {
			alertBack(w, r, "Falha: "+err.Error())
			return
		}
		alertBack(w, r, "Regra removida.")
	case "toggle":
		if err := s.store.SetAlertRuleEnabled(id, !rule.Enabled); err != nil {
			alertBack(w, r, "Falha: "+err.Error())
			return
		}
		alertBack(w, r, map[bool]string{true: "Regra desligada.", false: "Regra ligada."}[rule.Enabled])
	default:
		http.NotFound(w, r)
	}
}

// handleAlertDefaults recreates the default rules that were deleted and resets the others to
// their shipped values.
func (s *Server) handleAlertDefaults(w http.ResponseWriter, r *http.Request) {
	if err := alerts.RestoreDefaults(s.store); err != nil {
		alertBack(w, r, fmt.Sprintf("Falha ao restaurar: %v", err))
		return
	}
	alertBack(w, r, "Regras padrão restauradas.")
}
