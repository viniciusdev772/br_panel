package alerts

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// Defaults are the rules created the first time and restored by "restaurar padrões". BuiltinKey
// identifies each one.
func Defaults() []store.AlertRule {
	host := func(key, name, metric, label, op string, th float64, forS int, sev string) store.AlertRule {
		return store.AlertRule{BuiltinKey: key, Name: name, Kind: KindThreshold, TargetKind: "host", Metric: metric, Label: label, Op: op, Threshold: th, ForSeconds: forS, Severity: sev, Enabled: true}
	}
	return []store.AlertRule{
		host("cpu_high", "CPU do servidor alta", "cpu.used", "", ">", 90, 300, "warn"),
		host("cpu_steal", "CPU roubada pelo vizinho (steal)", "cpu.steal", "", ">", 10, 300, "warn"),
		host("iowait_high", "Disco lento (iowait)", "cpu.iowait", "", ">", 30, 600, "warn"),
		host("mem_low", "Pouca memória livre", "mem.avail_pct", "", "<", 10, 300, "warn"),
		host("swap_high", "Swap em uso", "swap.pct", "", ">", 50, 600, "warn"),
		host("disk_warn", "Disco quase cheio", "fs.pct", "", ">", 85, 300, "warn"),
		host("disk_crit", "Disco cheio", "fs.pct", "", ">", 95, 300, "critical"),
		{BuiltinKey: "disk_fill", Name: "Disco enche em menos de 48 horas", Kind: KindDiskFill, TargetKind: "host", Metric: "fs.used", Op: "<", Threshold: 48, Severity: "warn", Enabled: true},
		host("psi_mem", "Servidor travando por falta de memória", "psi.mem.full", "", ">", 10, 300, "warn"),
		{BuiltinKey: "offline", Name: "Servidor sem contato", Kind: KindOffline, TargetKind: "host", Op: ">", ForSeconds: 180, Severity: "critical", Enabled: true},
		{BuiltinKey: "restart_loop", Name: "App reiniciando sem parar", Kind: KindRestartLoop, TargetKind: "app", Metric: "restarts", Op: ">", Threshold: 3, ForSeconds: 600, Severity: "warn", Enabled: true},
		{BuiltinKey: "oom", Name: "App sem memória (OOM)", Kind: KindOOM, TargetKind: "app", Op: ">", ForSeconds: 600, Severity: "warn", Enabled: true},
		{BuiltinKey: "cert", Name: "Certificado perto de vencer", Kind: KindCert, TargetKind: "app", Op: "<", Threshold: 14, Severity: "warn", Enabled: true},
		{BuiltinKey: "app_mem", Name: "App perto do limite de memória", Kind: KindThreshold, TargetKind: "app", Metric: "mem.limit_pct", Op: ">", Threshold: 90, ForSeconds: 300, Severity: "warn", Enabled: true},
		{BuiltinKey: "db_mem", Name: "Banco perto do limite de memória", Kind: KindThreshold, TargetKind: "db", Metric: "mem.limit_pct", Op: ">", Threshold: 90, ForSeconds: 300, Severity: "warn", Enabled: true},
	}
}

const seededKey = "defaults_seeded"

// EnsureDefaults creates the default rules once. A panel where the admin deleted them all does
// not get them back on the next start; RestoreDefaults does that on request.
func (e *Evaluator) EnsureDefaults() error {
	return EnsureDefaults(e.Store)
}

// EnsureDefaults is the Evaluator method without an Evaluator, for the server's first request.
func EnsureDefaults(st *store.Store) error {
	if st.AlertMeta(seededKey) != "" {
		return nil
	}
	if err := RestoreDefaults(st); err != nil {
		return err
	}
	return st.SetAlertMeta(seededKey, "1")
}

// RestoreDefaults recreates the missing default rules and resets the ones that exist (and are
// still marked builtin) to the shipped values. Rules the admin made are not touched.
func RestoreDefaults(st *store.Store) error {
	have := map[string]store.AlertRule{}
	for _, r := range st.ListAlertRules() {
		if r.BuiltinKey != "" {
			have[r.BuiltinKey] = r
		}
	}
	for _, d := range Defaults() {
		if cur, ok := have[d.BuiltinKey]; ok {
			d.ID, d.Channels = cur.ID, cur.Channels
			if err := st.UpdateAlertRule(d); err != nil {
				return err
			}
			continue
		}
		if _, err := st.AddAlertRule(d); err != nil {
			return err
		}
	}
	return nil
}

var (
	metricRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+){0,3}$`)
	// labelRe covers mount points (/var/lib) and interface names.
	labelRe  = regexp.MustCompile(`^[A-Za-z0-9_./@:+-]{0,128}$`)
	targetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
)

// ValidateRule checks a rule before it is stored; it also normalizes blanks.
func ValidateRule(r *store.AlertRule, channelExists func(int64) bool) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len([]rune(r.Name)) > 80 || strings.ContainsAny(r.Name, "\r\n") {
		return errors.New("o nome da regra precisa ter de 1 a 80 caracteres, em uma linha")
	}
	if !slices.Contains(Kinds, r.Kind) {
		return fmt.Errorf("tipo de regra desconhecido: %q (use %s)", r.Kind, strings.Join(Kinds, ", "))
	}
	if !slices.Contains([]string{"host", "app", "db"}, r.TargetKind) {
		return errors.New("o alvo precisa ser host, app ou db")
	}
	if r.Target != "" && !targetRe.MatchString(r.Target) {
		return errors.New("nome do alvo inválido")
	}
	if r.Op == "" {
		r.Op = ">"
	}
	if r.Op != ">" && r.Op != "<" {
		return errors.New("o operador precisa ser > ou <")
	}
	if r.Severity == "" {
		r.Severity = "warn"
	}
	if r.Severity != "warn" && r.Severity != "critical" {
		return errors.New("a gravidade precisa ser warn ou critical")
	}
	if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) || math.Abs(r.Threshold) > 1e18 {
		return errors.New("limite inválido")
	}
	if r.ForSeconds < 0 || r.ForSeconds > 7*24*3600 {
		return errors.New("a duração precisa ficar entre 0 e 7 dias")
	}
	if !labelRe.MatchString(r.Label) {
		return errors.New("rótulo inválido")
	}
	switch r.Kind {
	case KindThreshold, KindDiskFill, KindRestartLoop:
		if !metricRe.MatchString(r.Metric) {
			return errors.New("informe a métrica (ex.: cpu.used)")
		}
	case KindOffline:
		r.TargetKind = "host"
	}
	if r.Kind == KindDiskFill {
		r.Metric, r.TargetKind = "fs.used", "host"
	}
	if r.Kind == KindRestartLoop {
		r.Metric = "restarts"
	}
	if r.Kind == KindCert || r.Kind == KindOOM {
		r.Metric, r.TargetKind = "", "app"
	}
	seen := map[int64]bool{}
	var ids []int64
	for _, id := range r.Channels {
		if channelExists != nil && !channelExists(id) {
			return fmt.Errorf("não existe o canal %d", id)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	r.Channels = ids
	if r.Channels == nil {
		r.Channels = []int64{}
	}
	return nil
}
