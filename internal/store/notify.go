package store

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// MaxNotifyChannels bounds the channels a panel keeps.
const MaxNotifyChannels = 20

// DefaultNotifyTopics are what a channel with no topic list receives: everything except the
// "backup succeeded" noise.
var DefaultNotifyTopics = []string{TopicDeployOK, TopicDeployFail, TopicRollback, TopicBackupFail, TopicUnhealthy, TopicOOM, TopicCrash, TopicJobFail, TopicDiskLow}

// NotifyTopics are all the topics a channel may subscribe to.
var NotifyTopics = append(slices.Clone(DefaultNotifyTopics), TopicBackupOK)

// NotifyConfig is the secret part of a channel: the address, token or chat. It is stored as JSON
// sealed with the panel key and never leaves the server (the API shows only a masked address).
type NotifyConfig struct {
	URL     string `json:"url,omitempty"`
	Token   string `json:"token,omitempty"`
	Chat    string `json:"chat,omitempty"`
	Private bool   `json:"private,omitempty"`

	// Email (SMTP) channel. The whole config is sealed, so the password is too.
	Host string   `json:"host,omitempty"`
	Port int      `json:"port,omitempty"`
	User string   `json:"user,omitempty"`
	Pass string   `json:"pass,omitempty"`
	From string   `json:"from,omitempty"`
	To   []string `json:"to,omitempty"`
	TLS  string   `json:"tls,omitempty"`
}

// NotifyChannel is where the panel sends events. Topics and Apps are filters; empty means the
// default topics and every app.
type NotifyChannel struct {
	ID      int64
	Name    string
	Kind    string // discord | slack | telegram | ntfy | webhook
	Config  NotifyConfig
	Topics  []string
	Apps    []string
	Enabled bool
	Created time.Time
	Broken  bool // the sealed config could not be opened (key lost): listed so it can be replaced
}

// Wants reports whether the channel should receive an event of this topic about this resource.
func (c NotifyChannel) Wants(topic, resource string) bool {
	if !c.Enabled || c.Broken || topic == "" {
		return false
	}
	topics := c.Topics
	if len(topics) == 0 {
		topics = DefaultNotifyTopics
	}
	if !slices.Contains(topics, topic) {
		return false
	}
	return len(c.Apps) == 0 || slices.Contains(c.Apps, resource)
}

const notifyCols = `id, name, kind, config, topics, apps, enabled, created`

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Store) scanNotify(r rowScanner) (NotifyChannel, error) {
	var c NotifyChannel
	var cfg, topics, apps string
	var en, created int64
	if err := r.Scan(&c.ID, &c.Name, &c.Kind, &cfg, &topics, &apps, &en, &created); err != nil {
		return c, err
	}
	c.Topics, c.Apps, c.Enabled, c.Created = splitList(topics), splitList(apps), en != 0, time.Unix(created, 0)
	plain, err := s.unseal(cfg)
	if err == nil {
		err = json.Unmarshal([]byte(plain), &c.Config)
	}
	c.Broken = err != nil
	return c, nil
}

// AddNotifyChannel stores a channel with its configuration sealed. ErrExists when the name is
// taken, ErrNoKey when the panel has no key.
func (s *Store) AddNotifyChannel(c NotifyChannel) (int64, error) {
	raw, _ := json.Marshal(c.Config)
	sealed, err := s.seal(string(raw))
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`INSERT INTO notify_channels (name, kind, config, topics, apps, enabled, created) VALUES (?, ?, ?, ?, ?, 1, ?)`,
		c.Name, c.Kind, sealed, strings.Join(c.Topics, ","), strings.Join(c.Apps, ","), time.Now().Unix())
	if isConstraint(err) {
		return 0, ErrExists
	}
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListNotifyChannels returns every channel, by name.
func (s *Store) ListNotifyChannels() []NotifyChannel {
	rows, err := s.db.Query(`SELECT ` + notifyCols + ` FROM notify_channels ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []NotifyChannel
	for rows.Next() {
		if c, err := s.scanNotify(rows); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// GetNotifyChannel returns the channel with this id.
func (s *Store) GetNotifyChannel(id int64) (NotifyChannel, bool) {
	c, err := s.scanNotify(s.db.QueryRow(`SELECT `+notifyCols+` FROM notify_channels WHERE id = ?`, id))
	return c, err == nil
}

// SetNotifyEnabled turns a channel on or off.
func (s *Store) SetNotifyEnabled(id int64, on bool) error {
	_, err := s.db.Exec(`UPDATE notify_channels SET enabled = ? WHERE id = ?`, b2i(on), id)
	return err
}

// DeleteNotifyChannel removes a channel.
func (s *Store) DeleteNotifyChannel(id int64) error {
	_, err := s.db.Exec(`DELETE FROM notify_channels WHERE id = ?`, id)
	return err
}

// SetDeployToken saves the SHA-256 (hex) of an app's deploy trigger token; "" turns the trigger
// off. ErrNotFound when the app does not exist.
func (s *Store) SetDeployToken(app, hash string) error {
	res, err := s.db.Exec(`UPDATE apps SET deploy_token = ? WHERE name = ?`, hash, app)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// HasDeployToken reports whether the app's deploy trigger is on.
func (s *Store) HasDeployToken(app string) bool {
	var h string
	return s.db.QueryRow(`SELECT deploy_token FROM apps WHERE name = ?`, app).Scan(&h) == nil && h != ""
}

// AppByDeployToken finds the app whose trigger token has this SHA-256 (hex). An empty hash never
// matches: apps with the trigger off store "".
func (s *Store) AppByDeployToken(hash string) (App, bool) {
	if hash == "" {
		return App{}, false
	}
	var name string
	if s.db.QueryRow(`SELECT name FROM apps WHERE deploy_token = ?`, hash).Scan(&name) != nil {
		return App{}, false
	}
	return s.Get(name)
}

// DeployTokenHash returns the stored SHA-256 (hex) of the app's trigger token, "" when it is off.
func (s *Store) DeployTokenHash(app string) string {
	var h string
	_ = s.db.QueryRow(`SELECT deploy_token FROM apps WHERE name = ?`, app).Scan(&h)
	return h
}
