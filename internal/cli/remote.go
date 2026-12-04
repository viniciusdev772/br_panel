package cli

import (
	"bufio"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultPort is where the panel listens until it gets a domain with SSL.
const DefaultPort = "8080"

// config is what `brpanel login` saves on the machine running the CLI (never on the server).
type config struct {
	Server string `json:"server"` // base URL, e.g. https://painel.example.com
	Token  string `json:"token"`
}

// configDir is a variable so tests can use a temporary directory.
var configDir = os.UserConfigDir

func configPath() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "brpanel", "config.json"), nil
}

func loadConfig() (config, bool) {
	p, err := configPath()
	if err != nil {
		return config{}, false
	}
	b, err := os.ReadFile(p)
	var c config
	if err != nil || json.Unmarshal(b, &c) != nil || c.Server == "" || c.Token == "" {
		return config{}, false
	}
	return c, true
}

func saveConfig(c config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(c)
	if err := os.WriteFile(p, b, 0o600); err != nil { // the token is a password: owner only (Windows keeps it in the user profile)
		return err
	}
	// WriteFile keeps the mode of a file that already existed (an older login, a copied config).
	return os.Chmod(p, 0o600)
}

// termSafe is what Run prints through when the output is a terminal. App names, log lines and
// error texts come from the server, and logs come from whatever the apps print: an escape sequence
// in them could rewrite the screen (hide a line, fake an "OK:"), set the window title or, on some
// terminals, answer back as if typed. Colours (SGR) pass; every other control character is dropped.
// Output that is piped or redirected is left byte for byte.
type termSafe struct {
	w    io.Writer
	pend []byte // an unfinished sequence at the end of the last write
}

func (t *termSafe) Write(p []byte) (int, error) {
	data := append(t.pend, p...)
	t.pend = nil
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		b := data[i]
		switch {
		case b == 0x1b:
			k := i + 1
			if k < len(data) && data[k] != '[' {
				i++ // not a CSI sequence: only the ESC goes, the rest is plain text
				continue
			}
			for k++; k < len(data) && (data[k] == ';' || data[k] >= '0' && data[k] <= '9'); k++ {
			}
			switch {
			case k >= len(data) && k-i <= 32:
				t.pend = append([]byte{}, data[i:]...)
				i = len(data)
			case k < len(data) && data[k] == 'm':
				out = append(out, data[i:k+1]...)
				i = k + 1
			default:
				i++
			}
		case b == 0xc2: // U+0080..U+009F, the 8-bit controls (CSI is U+009B), as UTF-8
			switch {
			case i+1 >= len(data):
				t.pend = []byte{b}
				i++
			case data[i+1] >= 0x80 && data[i+1] <= 0x9f:
				i += 2
			default:
				out = append(out, b)
				i++
			}
		case b == '\r': // kept only as part of a line ending: alone it would overwrite the line
			switch {
			case i+1 >= len(data):
				t.pend = []byte{b}
			case data[i+1] == '\n':
				out = append(out, b)
			default:
				// A progress bar (npm, pip, docker pull) redraws its line with a lone CR: each
				// state goes on a line of its own instead of hiding the one before.
				out = append(out, '\n')
			}
			i++
		case b < 0x20 && b != '\n' && b != '\t', b == 0x7f:
			i++
		default:
			out = append(out, b)
			i++
		}
	}
	if _, err := t.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// flush releases what the last write left pending once the output is over: a lone CR becomes the
// line break it stands for, an unfinished escape sequence loses its ESC (as in Write), and half
// a UTF-8 character is dropped.
func (t *termSafe) flush() {
	p := t.pend
	t.pend = nil
	switch {
	case len(p) == 0:
	case p[0] == '\r':
		_, _ = t.w.Write([]byte{'\n'})
	case p[0] == 0x1b && len(p) > 1:
		_, _ = t.w.Write(p[1:])
	}
}

// flushTerminal ends the output of Run on w (see forTerminal).
func flushTerminal(w io.Writer) {
	if t, ok := w.(*termSafe); ok {
		t.flush()
	}
}

// forTerminal wraps w in termSafe when it is a terminal.
func forTerminal(w io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return &termSafe{w: w}
		}
	}
	return w
}

// bearerRT adds the access token to every request.
type bearerRT struct {
	token string
	next  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// normalizeServer accepts what people type: a domain (https), an IP (http on the panel's port 8080)
// or a full URL. plain is true when the token would cross the network unencrypted.
func normalizeServer(in string) (base string, plain bool, err error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", false, errors.New("o endereço do servidor está vazio")
	}
	if !strings.Contains(in, "://") {
		u, perr := url.Parse("//" + in)
		if perr != nil || u.Hostname() == "" {
			return "", false, fmt.Errorf("endereço inválido: %q", in)
		}
		host := u.Host // path, query and spaces typed after the address are dropped
		if net.ParseIP(u.Hostname()) != nil || u.Hostname() == "localhost" {
			if u.Port() == "" {
				host = net.JoinHostPort(u.Hostname(), DefaultPort)
			}
			in = "http://" + host
		} else {
			in = "https://" + host
		}
	}
	u, perr := url.Parse(in)
	if perr != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false, fmt.Errorf("endereço inválido: %q (use um domínio, um IP ou http(s)://…)", in)
	}
	return u.Scheme + "://" + u.Host, u.Scheme == "http" && !isLoopback(u.Hostname()), nil
}

// prompt asks one line on stderr and reads the answer; secret turns off the echo when stdin is a terminal.
func prompt(in *bufio.Reader, src io.Reader, label string, secret bool) string {
	fmt.Fprint(os.Stderr, label)
	tty := false
	if f, ok := src.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			tty = true
		}
	}
	if secret && tty {
		off := exec.Command("stty", "-echo")
		off.Stdin = os.Stdin
		if off.Run() == nil {
			defer func() {
				on := exec.Command("stty", "echo")
				on.Stdin = os.Stdin
				_ = on.Run()
				fmt.Fprintln(os.Stderr)
			}()
		}
	}
	line, _ := in.ReadString('\n')
	return strings.TrimSpace(line)
}

func isTerminal(src io.Reader) bool {
	f, ok := src.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// explain turns connection failures of a remote server into something an agent can act on.
func explain(err error, base string) error {
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var inv x509.CertificateInvalidError
	switch {
	case errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &inv):
		return fail("o certificado SSL de "+base+" não é confiável ou não é do endereço usado",
			"DICA: use o domínio do painel (com SSL válido) em vez do IP, ou corrija o certificado")
	}
	var op *net.OpError
	if errors.As(err, &op) || strings.Contains(err.Error(), "no such host") {
		return fail("não consegui conectar a "+base,
			"DICA: confira o endereço, a porta (padrão "+DefaultPort+") e se o firewall do servidor deixa passar",
			"DICA: para trocar de servidor: brpanel login ENDEREÇO")
	}
	return err
}
