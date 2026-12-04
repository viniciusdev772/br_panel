package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Email is the SMTP channel: Host, Port, User/Pass (optional), From, To and TLS.
const Email = "email"

// TLS modes of the email channel: STARTTLS on the usual submission port (587), implicit TLS on
// 465, or none (only for a relay of your own network, with Private).
const (
	TLSStartTLS = "starttls"
	TLSImplicit = "tls"
	TLSNone     = "none"
)

// MaxRecipients bounds the To list.
const MaxRecipients = 10

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// tlsConfig builds the TLS settings of one connection; tests replace it to trust a fake server.
var tlsConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12} }

// noCRLF refuses control characters: a line break in any field would inject headers or SMTP commands.
func noCRLF(what, s string) error {
	if strings.ContainsAny(s, "\r\n\x00") {
		return fmt.Errorf("%s não pode ter quebra de linha", what)
	}
	return nil
}

func plainAddress(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if err := noCRLF(what, s); err != nil {
		return "", err
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" || len(s) > 254 {
		return "", fmt.Errorf("%s inválido: use só o endereço, ex.: avisos@exemplo.com.br", what)
	}
	return s, nil
}

func validateEmail(c Channel) error {
	if err := noCRLF("o servidor SMTP", c.Host); err != nil {
		return err
	}
	if !hostRe.MatchString(c.Host) && net.ParseIP(strings.Trim(c.Host, "[]")) == nil {
		return errors.New("servidor SMTP inválido (ex.: smtp.exemplo.com.br)")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("a porta SMTP precisa ficar entre 1 e 65535")
	}
	switch c.TLS {
	case TLSStartTLS, TLSImplicit:
	case TLSNone:
		if !c.Private {
			return errors.New("sem TLS só vale para um servidor de e-mail da sua rede (marque rede privada)")
		}
	default:
		return errors.New("a segurança da conexão deve ser starttls ou tls")
	}
	if err := noCRLF("o usuário", c.User); err != nil {
		return err
	}
	if err := noCRLF("a senha", c.Pass); err != nil {
		return err
	}
	if len(c.User) > 256 || len(c.Pass) > 512 {
		return errors.New("usuário ou senha longos demais")
	}
	if _, err := plainAddress("o remetente", c.From); err != nil {
		return err
	}
	if len(c.To) == 0 || len(c.To) > MaxRecipients {
		return fmt.Errorf("informe de 1 a %d destinatários", MaxRecipients)
	}
	for _, t := range c.To {
		if _, err := plainAddress("o destinatário", t); err != nil {
			return err
		}
	}
	return nil
}

// cleanLine makes event text safe for a header: one line, no control characters.
func cleanLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
}

// emailMessage builds the full message: text and simple HTML alternatives.
func emailMessage(c Channel, ev Event) ([]byte, error) {
	ev.App = cleanLine(ev.App)
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	title := Title(ev.Topic)
	if ev.App != "" {
		title += " — " + ev.App
	}
	subject := mime.QEncoding.Encode("utf-8", "[BR Panel] "+cleanLine(title))
	var id [12]byte
	_, _ = rand.Read(id[:])
	domain := "brpanel.local"
	if _, d, ok := strings.Cut(c.From, "@"); ok && hostRe.MatchString(d) {
		domain = d
	}
	var b strings.Builder
	w := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	w("From", c.From)
	w("To", strings.Join(c.To, ", "))
	w("Subject", subject)
	w("Date", ev.Time.Format(time.RFC1123Z))
	w("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+domain+">")
	w("MIME-Version", "1.0")
	w("Auto-Submitted", "auto-generated")
	mw := multipart.NewWriter(&b)
	w("Content-Type", "multipart/alternative; boundary="+mw.Boundary())
	b.WriteString("\r\n")
	part := func(ctype, body string) error {
		p, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {ctype + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		q := quotedprintable.NewWriter(p)
		if _, err := q.Write([]byte(body)); err != nil {
			return err
		}
		return q.Close()
	}
	if err := part("text/plain", text(ev)+"\n"); err != nil {
		return nil, err
	}
	if err := part("text/html", htmlBody(title, ev)); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func htmlBody(title string, ev Event) string {
	color := "#1f7a3d"
	switch ev.Level {
	case "error":
		color = "#b3261e"
	case "warn":
		color = "#8a5a00"
	}
	msg := strings.ReplaceAll(html.EscapeString(ev.Message), "\n", "<br>")
	return `<!doctype html><html><body style="font-family:sans-serif;color:#222">` +
		`<h2 style="margin:0 0 8px;color:` + color + `">` + html.EscapeString(title) + `</h2>` +
		`<p style="margin:0 0 8px">` + msg + `</p>` +
		`<p style="margin:0;color:#666;font-size:12px">` + html.EscapeString(ev.Time.Format("02/01/2006 15:04")) + ` · BR Panel</p></body></html>` + "\n"
}

// sendEmail delivers ev over SMTP. The error text never contains the password.
func sendEmail(ctx context.Context, c Channel, ev Event) error {
	if err := validateEmail(c); err != nil {
		return err
	}
	msg, err := emailMessage(c, ev)
	if err != nil {
		return err
	}
	d := &net.Dialer{Timeout: Timeout}
	if !c.Private {
		d.Control = refusePrivate
	}
	addr := net.JoinHostPort(strings.Trim(c.Host, "[]"), strconv.Itoa(c.Port))
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("falha de rede: %w", unwrapNet(err))
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * Timeout))
	if dl, ok := ctx.Deadline(); ok && dl.Before(time.Now().Add(3*Timeout)) {
		_ = conn.SetDeadline(dl)
	}
	host := strings.Trim(c.Host, "[]")
	if c.TLS == TLSImplicit {
		tc := tls.Client(conn, tlsConfig(host))
		if err := tc.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("falha no TLS: %w", err)
		}
		conn = tc
	}
	cl, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("o servidor de e-mail não respondeu direito: %w", err)
	}
	defer cl.Close()
	if c.TLS == TLSStartTLS {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return errors.New("o servidor não oferece STARTTLS; use a porta 465 com TLS ou outro servidor")
		}
		if err := cl.StartTLS(tlsConfig(host)); err != nil {
			return fmt.Errorf("falha no STARTTLS: %w", err)
		}
	}
	if c.User != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Pass, host)); err != nil {
			return fmt.Errorf("o servidor recusou o usuário ou a senha: %s", scrub(err, c.Pass))
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return fmt.Errorf("remetente recusado: %w", err)
	}
	for _, t := range c.To {
		if err := cl.Rcpt(t); err != nil {
			return fmt.Errorf("destinatário %s recusado: %w", t, err)
		}
	}
	wc, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msg); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("o servidor não aceitou a mensagem: %w", err)
	}
	return cl.Quit()
}

func unwrapNet(err error) error {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return oe.Err
	}
	return err
}

// scrub removes a secret that a server echoed back in its error text.
func scrub(err error, secret string) string {
	s := err.Error()
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return s
}
