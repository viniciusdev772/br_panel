// Package notify sends one panel event (a deploy that failed, a backup that did not finish…) to a
// chat or webhook: Discord, Slack, Telegram, ntfy or a generic JSON webhook. It only uses the
// standard library and knows nothing about the store: the caller passes plain values.
//
// A send never takes longer than Timeout (twice, with one retry), follows redirects only inside
// the same host, and talks https only; the single exception is a channel marked Private (ntfy or
// webhook on a machine of your own network), which may use http and private addresses.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Kinds of channel.
const (
	Discord  = "discord"
	Slack    = "slack"
	Telegram = "telegram"
	Ntfy     = "ntfy"
	Webhook  = "webhook"
	// Email (SMTP) is declared in email.go.
)

// Kinds lists them in the order the panel shows them.
var Kinds = []string{Discord, Slack, Telegram, Ntfy, Webhook, Email}

// Timeout is the time limit of one attempt.
const Timeout = 5 * time.Second

// Channel is where to send. Which fields matter depends on Kind:
// discord/slack/webhook use URL, telegram uses Token and Chat, ntfy uses URL (the topic address)
// and optionally Token (access token of a protected topic).
type Channel struct {
	Kind    string
	URL     string
	Token   string
	Chat    string
	Private bool // ntfy/webhook/email only: allow http and private addresses

	// Email (SMTP) only.
	Host string
	Port int
	User string
	Pass string
	From string
	To   []string
	TLS  string // starttls | tls | none
}

// Event is what happened.
type Event struct {
	Topic   string // deploy_fail, backup_fail…
	Level   string // info | warn | error
	App     string // the app or database the event is about
	Message string
	Time    time.Time
}

// Titles are the headings of the messages, by topic.
var Titles = map[string]string{
	"deploy_ok":   "Deploy concluído",
	"deploy_fail": "Deploy falhou",
	"rollback":    "Versão anterior restaurada",
	"backup_fail": "Backup falhou",
	"backup_ok":   "Backup concluído",
	"unhealthy":   "Aplicação sem saúde",
	"oom":         "Aplicação sem memória",
	"crash":       "Aplicação caiu",
	"job_fail":    "Tarefa agendada falhou",
	"disk_low":    "Pouco espaço em disco",
	"test":        "Teste de notificação",

	"alert":          "Alerta do painel",
	"alert_resolved": "Alerta resolvido",
}

// Title is the heading of ev's message.
func Title(topic string) string {
	if t, ok := Titles[topic]; ok {
		return t
	}
	return "Aviso do BR Panel"
}

// text is the message as plain text: heading, application and detail.
func text(ev Event) string {
	var b strings.Builder
	b.WriteString(Title(ev.Topic))
	if ev.App != "" {
		b.WriteString(" — " + ev.App)
	}
	if ev.Message != "" {
		b.WriteString("\n" + ev.Message)
	}
	return b.String()
}

var (
	telegramToken = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,80}$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{4,31})$`)
)

// Validate checks a channel before it is saved: the kind, the address (right host for the hosted
// services, https unless Private) and the Telegram identifiers.
func Validate(c Channel) error {
	if c.Private && c.Kind != Ntfy && c.Kind != Webhook && c.Kind != Email {
		return errors.New("a opção de rede privada só vale para ntfy, webhook e e-mail")
	}
	switch c.Kind {
	case Email:
		return validateEmail(c)
	case Telegram:
		if !telegramToken.MatchString(c.Token) {
			return errors.New("o token do bot do Telegram parece inválido (formato 123456:ABC…)")
		}
		if !telegramChat.MatchString(c.Chat) {
			return errors.New("o chat do Telegram é um número (pode ser negativo) ou @canal")
		}
		return nil
	case Discord, Slack, Ntfy, Webhook:
	default:
		return fmt.Errorf("tipo de canal desconhecido: %q", c.Kind)
	}
	u, err := checkURL(c)
	if err != nil {
		return err
	}
	host := strings.ToLower(u.Hostname())
	switch c.Kind {
	case Discord:
		if host != "discord.com" && host != "discordapp.com" && !strings.HasSuffix(host, ".discord.com") && !strings.HasSuffix(host, ".discordapp.com") || !strings.HasPrefix(u.Path, "/api/webhooks/") {
			return errors.New("o endereço do Discord deve ser https://discord.com/api/webhooks/…")
		}
	case Slack:
		if host != "hooks.slack.com" || !strings.HasPrefix(u.Path, "/services/") {
			return errors.New("o endereço do Slack deve ser https://hooks.slack.com/services/…")
		}
	case Ntfy:
		if strings.Trim(u.Path, "/") == "" || strings.Contains(strings.Trim(u.Path, "/"), "/") {
			return errors.New("o endereço do ntfy deve incluir o tópico, ex.: https://ntfy.sh/meu-topico")
		}
	}
	return nil
}

// checkURL parses the address and applies the scheme rule.
func checkURL(c Channel) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("endereço inválido (use https://… sem usuário e senha na URL)")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && c.Private:
	default:
		return nil, errors.New("o endereço precisa começar com https://")
	}
	if len(c.URL) > 2048 {
		return nil, errors.New("endereço longo demais")
	}
	return u, nil
}

// newClient builds the HTTP client of one send; tests replace it to reach httptest servers.
var newClient = func(c Channel) *http.Client {
	d := &net.Dialer{Timeout: Timeout}
	if !c.Private {
		d.Control = refusePrivate
	}
	return &http.Client{
		Timeout:       Timeout,
		Transport:     &http.Transport{DialContext: d.DialContext, Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: Timeout, DisableKeepAlives: true},
		CheckRedirect: sameHostRedirect,
	}
}

// refusePrivate stops a connection to loopback, private, link-local and similar addresses: a
// hosted service never lives there, and the panel must not be turned into a way to reach them.
func refusePrivate(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if internalAddr(ip) {
		return errors.New("endereço de rede privada não permitido para este canal")
	}
	return nil
}

// reservedNets are ranges that are not the public internet and that netip's own predicates do not
// cover: carrier-grade NAT (what cloud providers and Tailscale use for internal addresses), "this
// network", the IETF protocol and benchmark blocks, the reserved class E with broadcast, and the
// IPv6 prefixes that carry an IPv4 address inside (NAT64, 6to4, Teredo), which would otherwise
// reach a private IPv4 through a gateway.
var reservedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// internalAddr reports whether ip is anything but a public unicast address.
func internalAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range reservedNets {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// sameHostRedirect follows at most 3 redirects, and only to the same host over the same or a
// stronger scheme: a secret in the URL or in a header never leaves for another host.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return errors.New("redirecionamentos demais")
	}
	first := via[0].URL
	if req.URL.Host != first.Host || (first.Scheme == "https" && req.URL.Scheme != "https") {
		return http.ErrUseLastResponse
	}
	return nil
}

// retryDelay is the pause before the second attempt; a variable so tests do not wait.
var retryDelay = time.Second

// telegramBase is the Bot API address; a variable so tests can aim at a fake.
var telegramBase = "https://api.telegram.org"

// Send delivers ev to c, once more after a short pause when the first attempt fails with a
// network error, 429 or 5xx. The error never contains the channel's address or token.
func Send(ctx context.Context, c Channel, ev Event) error {
	if c.Kind == Email {
		err := sendEmail(ctx, c, ev)
		if err != nil && strings.HasPrefix(err.Error(), "falha de rede") {
			select {
			case <-time.After(retryDelay):
				err = sendEmail(ctx, c, ev)
			case <-ctx.Done():
			}
		}
		return err
	}
	req, err := build(ctx, c, ev)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(retryDelay):
			case <-ctx.Done():
				return last
			}
			req, _ = build(ctx, c, ev) // the body of the first request was consumed
		}
		retry, err := do(newClient(c), req)
		if err == nil {
			return nil
		}
		last = err
		if !retry {
			break
		}
	}
	return last
}

func do(cl *http.Client, req *http.Request) (retry bool, err error) {
	resp, err := cl.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // url.Error text carries the address: keep only the cause
			err = ue.Err
		}
		return true, fmt.Errorf("falha de rede: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, fmt.Errorf("o serviço respondeu %s", resp.Status)
}

// build makes the request for c's kind.
func build(ctx context.Context, c Channel, ev Event) (*http.Request, error) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	var target string
	var body []byte
	header := http.Header{}
	var err error
	switch c.Kind {
	case Discord:
		target, body, err = c.URL, discordBody(ev), nil
	case Slack:
		target, body, err = c.URL, mustJSON(map[string]any{"text": "*" + slackEscape(Title(ev.Topic)) + "*" + slackEscape(slackApp(ev)) + "\n" + slackEscape(ev.Message)}), nil
	case Telegram:
		target = telegramBase + "/bot" + c.Token + "/sendMessage"
		body = mustJSON(map[string]any{"chat_id": c.Chat, "text": text(ev), "disable_web_page_preview": true})
	case Webhook:
		target, body = c.URL, mustJSON(map[string]any{"event": ev.Topic, "app": ev.App, "message": ev.Message, "time": ev.Time.UTC().Format(time.RFC3339)})
	case Ntfy:
		target, body = c.URL, []byte(ev.Message)
		if ev.Message == "" {
			body = []byte(Title(ev.Topic))
		}
		title := Title(ev.Topic)
		if ev.App != "" {
			title += " — " + ev.App
		}
		header.Set("Title", asciiHeader(title))
		header.Set("Priority", ntfyPriority(ev.Level))
		header.Set("Tags", ntfyTags(ev))
		if c.Token != "" {
			header.Set("Authorization", "Bearer "+c.Token)
		}
	default:
		return nil, fmt.Errorf("tipo de canal desconhecido: %q", c.Kind)
	}
	if c.Kind != Telegram { // Telegram's address is built here, not typed by the admin
		if _, err = checkURL(Channel{URL: target, Private: c.Private}); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("endereço inválido")
	}
	if c.Kind != Ntfy {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", "brpanel-notify")
	return req, nil
}

// slackEscape applies the three escapes Slack requires in message text: an unescaped "<!channel>"
// or "<@U123>" in an event would mention people (Discord's payload turns mentions off instead).
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func slackApp(ev Event) string {
	if ev.App == "" {
		return ""
	}
	return " — " + ev.App
}

func discordBody(ev Event) []byte {
	color := 0x3b82f6
	switch ev.Level {
	case "error":
		color = 0xef4444
	case "warn":
		color = 0xf59e0b
	}
	title := Title(ev.Topic)
	if ev.App != "" {
		title += " — " + ev.App
	}
	return mustJSON(map[string]any{
		"username": "BR Panel",
		"content":  title,
		"embeds": []map[string]any{{
			"title":       title,
			"description": ev.Message,
			"color":       color,
			"timestamp":   ev.Time.UTC().Format(time.RFC3339),
		}},
		"allowed_mentions": map[string]any{"parse": []string{}}, // an app message must never ping @everyone
	})
}

func ntfyPriority(level string) string {
	switch level {
	case "error":
		return "high"
	case "warn":
		return "default"
	}
	return "low"
}

func ntfyTags(ev Event) string {
	switch ev.Level {
	case "error":
		return "rotating_light," + ev.Topic
	case "warn":
		return "warning," + ev.Topic
	}
	return "white_check_mark," + ev.Topic
}

// asciiHeader keeps a header value to printable ASCII (HTTP headers are not UTF-8 safe).
func asciiHeader(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '—':
			return '-'
		case r >= 0x20 && r < 0x7f:
			return r
		case strings.ContainsRune("áàâãäÁÀÂÃÄ", r):
			return 'a'
		case strings.ContainsRune("éèêëÉÈÊË", r):
			return 'e'
		case strings.ContainsRune("íìîïÍÌÎÏ", r):
			return 'i'
		case strings.ContainsRune("óòôõöÓÒÔÕÖ", r):
			return 'o'
		case strings.ContainsRune("úùûüÚÙÛÜ", r):
			return 'u'
		case r == 'ç' || r == 'Ç':
			return 'c'
		}
		return -1
	}, s)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
