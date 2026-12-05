package templates

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Kinds of install form fields.
const (
	FieldText     = "text"     // free text (a user name, a time zone)
	FieldPassword = "password" // blank = a random value generated per install
	FieldBool     = "bool"     // a check box; the variable gets "true" or "false"
	FieldDatabase = "database" // pick a database of the panel; the variable references it
	FieldChoice   = "choice"   // pick one of Choices (a Windows version, a phone model)
)

// Choice is one option of a FieldChoice question: the value written and the text people read.
// MemMB, Cores and Arch say what the server needs for the option to work (zero or empty = nothing
// special): the install form recommends what fits the chosen server and greys out the rest, and
// the install refuses what cannot work there (Template.CheckFit).
type Choice struct {
	Value, Label string
	MemMB        int      // memory the whole server needs, in MB (what the option uses plus the rest)
	Cores        int      // processor cores the server needs
	Arch         []string // processors the option exists for; empty = every one the template runs on
}

// Field is one question of the install form; the answer becomes the variable Key of the app.
type Field struct {
	Key     string
	Label   string
	Hint    string
	Kind    string // one of the Field* constants; "" = FieldText
	Default string // text: initial value; bool: "true" or "false"
	Min     int    // text and password: minimum length
	// Optional: a blank text or password answer writes nothing (a relay's password, not a random one).
	Optional bool
	// Confirm: a bool field the person must tick for the install to go on (the explicit consent
	// to open ports to the whole internet). It is not written to the app's variables.
	Confirm bool
	// FromDomain: a blank text answer takes the main domain without its first label
	// (mail.example.com.br -> example.com.br).
	FromDomain bool
	// Database fields: the kinds offered and the value written
	// (references resolved at deploy, with {{db}} for its name: "${{{{db}}.URL}}").
	DBKinds []string
	Format  string
	// Choices are the options of a FieldChoice question; Default must be one of their values.
	Choices []Choice
	// Version: the answer of this choice is also the image version ({{version}}) unless the install
	// names one (the Android version is the tag of the emulator image).
	Version bool
	// Largest: a resource question (memory, cores) whose options grow down the list: the form
	// picks the largest that fits the server and still covers what the other answers need.
	Largest bool
}

// Credential is a login shown on the app page: the value of the app variable Key, or a fixed
// Value (an initial password the app itself sets).
type Credential struct {
	Label, Key, Value string
	Secret            bool // hidden until the person asks to see it
}

// Input field values are capped and plain: they end up in an env file and in a container's
// environment, so no control characters and no surrounding spaces.
const maxFieldLen = 200

var (
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	dbNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
)

// KindOf is the field's kind with the default filled in.
func (f Field) KindOf() string {
	if f.Kind == "" {
		return FieldText
	}
	return f.Kind
}

// On reports whether a bool field starts checked.
func (f Field) On() bool { return f.Default == "true" }

// fieldLines renders the answers. A missing answer takes the default; a blank password gets a
// random value; a database left blank writes nothing.
func fieldLines(fields []Field, answers map[string]string) ([]string, error) {
	return fieldLinesFor(fields, answers, "")
}

// fieldLinesFor is fieldLines for an install on domain: a FromDomain field left blank takes the
// domain without its first label.
func fieldLinesFor(fields []Field, answers map[string]string, domain string) ([]string, error) {
	var out []string
	for _, f := range fields {
		v, given := answers[f.Key]
		v = strings.TrimSpace(v)
		switch f.KindOf() {
		case FieldBool:
			on := f.On()
			if given {
				on = v == "true" || v == "on" || v == "1"
			}
			if f.Confirm {
				if !on {
					return nil, fmt.Errorf("%s: é preciso confirmar para continuar. %s", f.Label, f.Hint)
				}
				continue // a consent, not a setting of the app
			}
			v = fmt.Sprint(on)
		case FieldDatabase:
			if v == "" {
				continue
			}
			if !dbNameRe.MatchString(v) {
				return nil, fmt.Errorf("%s: nome de banco inválido", f.Label)
			}
			v = strings.ReplaceAll(f.Format, "{{db}}", v)
		case FieldChoice:
			if v == "" {
				v = f.Default
			}
			if !slices.ContainsFunc(f.Choices, func(c Choice) bool { return c.Value == v }) {
				return nil, fmt.Errorf("%s: escolha uma das opções da lista", f.Label)
			}
		case FieldPassword:
			if v == "" && f.Optional {
				continue
			}
			if v == "" {
				b := make([]byte, 24)
				if _, err := rand.Read(b); err != nil {
					return nil, err
				}
				v = hex.EncodeToString(b)
			}
			if err := checkFieldValue(f, v); err != nil {
				return nil, err
			}
		default:
			if v == "" {
				v = f.Default
			}
			if v == "" && f.FromDomain {
				v = parentDomain(domain)
			}
			if v == "" && f.Optional {
				continue
			}
			if err := checkFieldValue(f, v); err != nil {
				return nil, err
			}
			if f.FromDomain && !domainRe.MatchString(v) {
				return nil, fmt.Errorf("%s: informe um domínio válido, como exemplo.com.br", f.Label)
			}
		}
		out = append(out, f.Key+"="+v)
	}
	return out, nil
}

// domainRe is a plain lower-case DNS name with at least two labels; the server validates it again
// with validate.Domain.
var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// parentDomain drops the first label of a host (mail.example.com.br -> example.com.br); a name
// with only two labels is returned as it is.
func parentDomain(host string) string {
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	return strings.Join(parts[1:], ".")
}

func checkFieldValue(f Field, v string) error {
	switch {
	case len([]rune(v)) < max(f.Min, 1):
		return fmt.Errorf("%s: use pelo menos %d caracteres", f.Label, max(f.Min, 1))
	case len(v) > maxFieldLen:
		return fmt.Errorf("%s: no máximo %d caracteres", f.Label, maxFieldLen)
	case strings.ContainsFunc(v, func(r rune) bool {
		return unicode.IsControl(r) || r == '\'' || r == '"' || r == '`' || r == '$' || r == '\\'
	}):
		return fmt.Errorf("%s: não use aspas, crase, $, barra invertida nem quebras de linha", f.Label)
	case strings.TrimSpace(v) != v:
		return fmt.Errorf("%s: sem espaços no começo ou no fim", f.Label)
	}
	return nil
}

// validChoices: the options of a choice field are distinct, labelled, safe values (they reach an env
// file), and the default is one of them.
func validChoices(f Field) bool {
	seen := map[string]bool{}
	for _, c := range f.Choices {
		if c.Label == "" || seen[c.Value] || checkFieldValue(f, c.Value) != nil {
			return false
		}
		seen[c.Value] = true
	}
	return len(f.Choices) > 0 && seen[f.Default]
}

// withoutKeys drops the variables a field answers, so the field wins over a preset value.
func withoutKeys(lines []string, fields []Field) []string {
	return slices.DeleteFunc(lines, func(l string) bool {
		k, _, _ := strings.Cut(l, "=")
		return slices.ContainsFunc(fields, func(f Field) bool { return f.Key == k })
	})
}

func validateFields(id string, t Template) error {
	seen := map[string]bool{}
	for _, f := range t.Fields {
		switch {
		case !envKeyRe.MatchString(f.Key) || seen[f.Key] || f.Label == "":
			return fmt.Errorf("%s: campo %q precisa de variável válida, única, e rótulo", id, f.Key)
		case !slices.Contains([]string{FieldText, FieldPassword, FieldBool, FieldDatabase, FieldChoice}, f.KindOf()):
			return fmt.Errorf("%s: tipo de campo inválido: %s", id, f.Kind)
		case f.KindOf() == FieldBool && f.Default != "true" && f.Default != "false":
			return fmt.Errorf("%s: campo %s precisa de padrão true ou false", id, f.Key)
		case f.Confirm && (f.KindOf() != FieldBool || f.Hint == ""):
			return fmt.Errorf("%s: a confirmação %s precisa ser um campo bool com explicação", id, f.Key)
		case f.FromDomain && f.KindOf() != FieldText:
			return fmt.Errorf("%s: FromDomain só vale para campo de texto (%s)", id, f.Key)
		case f.KindOf() == FieldDatabase && (len(f.DBKinds) == 0 || !strings.Contains(f.Format, "{{db}}")):
			return fmt.Errorf("%s: campo de banco %s precisa de tipos e de um formato com {{db}}", id, f.Key)
		case f.KindOf() == FieldText && f.Default != "" && checkFieldValue(f, f.Default) != nil:
			return fmt.Errorf("%s: padrão inválido no campo %s", id, f.Key)
		case f.KindOf() == FieldChoice && !validChoices(f):
			return fmt.Errorf("%s: a lista %s precisa de opções com valor e rótulo, e o padrão entre elas", id, f.Key)
		case (f.Version || f.Largest) && f.KindOf() != FieldChoice:
			return fmt.Errorf("%s: Version e Largest só valem para listas (%s)", id, f.Key)
		case f.Version && slices.ContainsFunc(f.Choices, func(c Choice) bool { return !ValidVersion(c.Value) }):
			return fmt.Errorf("%s: as opções de %s viram a versão da imagem e precisam ser versões válidas", id, f.Key)
		case f.Version && slices.ContainsFunc(t.Fields, func(o Field) bool { return o.Version && o.Key != f.Key }):
			return fmt.Errorf("%s: só uma pergunta pode escolher a versão", id)
		}
		for _, c := range f.Choices {
			switch {
			case c.MemMB < 0 || c.MemMB > 1<<20 || c.Cores < 0 || c.Cores > 1024:
				return fmt.Errorf("%s: requisitos fora da faixa na opção %s de %s", id, c.Value, f.Key)
			case slices.ContainsFunc(c.Arch, func(a string) bool {
				return (a != "amd64" && a != "arm64") || (t.Docker != nil && len(t.Docker.Arch) > 0 && !slices.Contains(t.Docker.Arch, a))
			}):
				return fmt.Errorf("%s: arquitetura inválida na opção %s de %s", id, c.Value, f.Key)
			}
		}
		seen[f.Key] = true
	}
	for _, c := range t.Credentials {
		if c.Label == "" || (c.Key == "") == (c.Value == "") {
			return fmt.Errorf("%s: credencial precisa de rótulo e de variável ou valor (só um)", id)
		}
	}
	return nil
}
