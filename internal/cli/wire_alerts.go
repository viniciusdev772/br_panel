package cli

// AlertInfo is one alert of /api/v1/alerts (active or resolved). Times are unix seconds;
// Resolved is nil while the alert is active.
type AlertInfo struct {
	ID        int64   `json:"id"`
	RuleID    int64   `json:"rule_id"`
	RuleName  string  `json:"rule_name"`
	Severity  string  `json:"severity"`
	Target    string  `json:"target"`
	Metric    string  `json:"metric"`
	Label     string  `json:"label"`
	Value     float64 `json:"value"`
	Threshold float64 `json:"threshold"`
	Started   int64   `json:"started"`
	Resolved  *int64  `json:"resolved"`
	Message   string  `json:"message"`
}

// AlertRuleInfo is one rule of /api/v1/alerts/rules.
type AlertRuleInfo struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	TargetKind string  `json:"target_kind"`
	Target     string  `json:"target"`
	Metric     string  `json:"metric"`
	Label      string  `json:"label"`
	Op         string  `json:"op"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int     `json:"for_seconds"`
	Severity   string  `json:"severity"`
	Channels   []int64 `json:"channels"`
	Enabled    bool    `json:"enabled"`
	Builtin    bool    `json:"builtin"`
}
