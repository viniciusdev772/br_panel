package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// notifyQueue is how many events may wait for a sender; beyond it they are dropped (a stuck chat
// service must never slow the panel down), the activity feed still has them.
const (
	notifyQueue   = 128
	notifyWorkers = 2
	notifyTimeout = 15 * time.Second
)

// startNotifier subscribes to the event feed and sends the events that carry a topic to the
// channels that want them. It never blocks the code that recorded the event.
func (s *Server) startNotifier(ctx context.Context) {
	s.store.Subscribe(func(ev store.Event) {
		if ev.Topic == "" {
			return
		}
		select {
		case s.notifyQ <- ev:
		default:
		}
	})
	for range notifyWorkers {
		go func() {
			for {
				select {
				case ev := <-s.notifyQ:
					s.dispatch(ctx, ev)
				case <-ctx.Done():
					return
				}
			}
		}()
	}
}

// dispatch sends ev to every enabled channel whose filters match. A failure is logged (the error
// text carries neither the address nor the token) and nothing else.
func (s *Server) dispatch(ctx context.Context, ev store.Event) {
	for _, c := range s.store.ListNotifyChannels() {
		if !c.Wants(ev.Topic, ev.Resource) {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, notifyTimeout)
		err := notify.Send(cctx, channelOf(c), notify.Event{Topic: ev.Topic, Level: ev.Level, App: ev.Resource, Message: ev.Message, Time: ev.TS})
		cancel()
		if err != nil {
			log.Printf("notificação %q (%s): %v", c.Name, c.Kind, err)
		}
	}
}

func channelOf(c store.NotifyChannel) notify.Channel {
	return notify.Channel{Kind: c.Kind, URL: c.Config.URL, Token: c.Config.Token, Chat: c.Config.Chat, Private: c.Config.Private,
		Host: c.Config.Host, Port: c.Config.Port, User: c.Config.User, Pass: c.Config.Pass, From: c.Config.From, To: c.Config.To, TLS: c.Config.TLS}
}

// notifyView is a channel as the page and /api/notify show it: never the address or the token.
type notifyView struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Target  string   `json:"target"` // host only (Telegram: the chat)
	Topics  []string `json:"topics"` // the effective list: the default one when none was chosen
	Apps    []string `json:"apps"`   // empty = all
	Enabled bool     `json:"enabled"`
	Broken  bool     `json:"broken,omitempty"`
}

type topicOpt struct {
	ID, Label string
	Default   bool
}

func topicOptions() []topicOpt {
	out := make([]topicOpt, 0, len(store.NotifyTopics))
	for _, t := range store.NotifyTopics {
		out = append(out, topicOpt{ID: t, Label: notify.Title(t), Default: slices.Contains(store.DefaultNotifyTopics, t)})
	}
	return out
}

func viewOf(c store.NotifyChannel) notifyView {
	v := notifyView{ID: c.ID, Name: c.Name, Kind: c.Kind, Topics: c.Topics, Apps: c.Apps, Enabled: c.Enabled, Broken: c.Broken}
	if len(v.Topics) == 0 {
		v.Topics = store.DefaultNotifyTopics
	}
	if v.Apps == nil {
		v.Apps = []string{}
	}
	switch {
	case c.Broken:
		v.Target = "segredo ilegível (a chave do painel mudou): recrie o canal"
	case c.Kind == notify.Email:
		v.Target = c.Config.Host + " → " + strings.Join(c.Config.To, ", ")
	case c.Kind == notify.Telegram:
		v.Target = "chat " + c.Config.Chat
	default:
		if u, err := url.Parse(c.Config.URL); err == nil {
			v.Target = u.Host
		}
	}
	return v
}

func (s *Server) notifyViews() []notifyView {
	out := []notifyView{}
	for _, c := range s.store.ListNotifyChannels() {
		out = append(out, viewOf(c))
	}
	return out
}

func (s *Server) handleAPINotify(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.notifyViews())
}

// listField reads a field that comes as repeated values (checkboxes) or a comma list (CLI).
func listField(r *http.Request, name string) []string {
	var out []string
	for _, v := range r.PostForm[name] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func notifyBack(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/integrations?msg="+url.QueryEscape(msg)+"#notificacoes", http.StatusSeeOther)
}

// handleNotifyAdd creates a channel. Validation happens here, before anything is stored: the
// address (right host, https), the Telegram identifiers, the topics and the apps.
func (s *Server) handleNotifyAdd(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	c := store.NotifyChannel{
		Name: strings.TrimSpace(r.PostFormValue("name")), Kind: strings.TrimSpace(r.PostFormValue("kind")),
		Config: store.NotifyConfig{URL: strings.TrimSpace(r.PostFormValue("url")), Token: strings.TrimSpace(r.PostFormValue("token")),
			Chat: strings.TrimSpace(r.PostFormValue("chat")), Private: r.PostFormValue("private") != "",
			Host: strings.TrimSpace(r.PostFormValue("host")), Port: atoiOr(r.PostFormValue("port"), 0), User: strings.TrimSpace(r.PostFormValue("user")),
			Pass: r.PostFormValue("password"), From: strings.TrimSpace(r.PostFormValue("from")), To: listField(r, "to"), TLS: strings.TrimSpace(r.PostFormValue("tls"))},
		Topics: listField(r, "topics"), Apps: listField(r, "apps"),
	}
	if c.Kind == notify.Email {
		if c.Config.TLS == "" {
			c.Config.TLS = notify.TLSStartTLS
		}
		if c.Config.Port == 0 { // the usual port of each mode
			c.Config.Port = map[bool]int{true: 465, false: 587}[c.Config.TLS == notify.TLSImplicit]
		}
	}
	err := validate.Name(c.Name)
	if err == nil && len(s.store.ListNotifyChannels()) >= store.MaxNotifyChannels {
		err = errors.New("o limite é de " + strconv.Itoa(store.MaxNotifyChannels) + " canais")
	}
	if err == nil {
		err = notify.Validate(channelOf(c))
	}
	for _, t := range c.Topics {
		if err == nil && !slices.Contains(store.NotifyTopics, t) {
			err = errors.New("assunto desconhecido: " + t)
		}
	}
	for _, a := range c.Apps {
		if _, ok := s.store.Get(a); err == nil && !ok {
			if _, isDB := s.store.GetDatabase(a); !isDB {
				err = errors.New("não existe aplicação nem banco chamado " + a)
			}
		}
	}
	if err == nil {
		if _, err = s.store.AddNotifyChannel(c); errors.Is(err, store.ErrExists) {
			err = errors.New("já existe um canal com esse nome")
		}
	}
	if err != nil {
		notifyBack(w, r, "Não salvo: "+err.Error())
		return
	}
	s.store.AddEvent("app", "notificações", "Canal de notificação criado: "+c.Name)
	notifyBack(w, r, "Canal criado. Use Testar para ver a mensagem chegar.")
}

// handleNotifyAction: delete, toggle (on/off) or test (sends a message now).
func (s *Server) handleNotifyAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c, ok := store.NotifyChannel{}, false
	if err == nil {
		c, ok = s.store.GetNotifyChannel(id)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch r.PathValue("action") {
	case "delete":
		if err := s.store.DeleteNotifyChannel(id); err != nil {
			notifyBack(w, r, "Falha: "+err.Error())
			return
		}
		s.store.AddEvent("app", "notificações", "Canal de notificação removido: "+c.Name)
		notifyBack(w, r, "Canal removido.")
	case "toggle":
		if err := s.store.SetNotifyEnabled(id, !c.Enabled); err != nil {
			notifyBack(w, r, "Falha: "+err.Error())
			return
		}
		notifyBack(w, r, map[bool]string{true: "Canal desativado.", false: "Canal ativado."}[c.Enabled])
	case "test":
		if c.Broken {
			notifyBack(w, r, "Falha: o segredo deste canal não pode mais ser lido; remova e crie o canal de novo.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), notifyTimeout)
		defer cancel()
		err := notify.Send(ctx, channelOf(c), notify.Event{Topic: "test", Level: "info", App: "", Message: "Se você está lendo isto, o canal " + c.Name + " funciona."})
		if err != nil {
			notifyBack(w, r, "Falha no teste: "+err.Error())
			return
		}
		notifyBack(w, r, "Mensagem de teste enviada.")
	default:
		http.NotFound(w, r)
	}
}

// atoiOr parses a whole number from a form field, def when it is blank or not a number.
func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}
