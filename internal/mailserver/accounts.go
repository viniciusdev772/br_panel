package mailserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Mailbox is an e-mail account of the domain.
type Mailbox struct {
	Name  string `json:"name"`  // the part before the @
	Email string `json:"email"` // name@domain
	// Protected accounts are the ones the panel itself relies on (reports go to postmaster@).
	Protected bool `json:"protected,omitempty"`
}

// Errors the screen can show as they are.
var (
	ErrNoDomain     = errors.New("o domínio ainda não existe no servidor de e-mail: rode a configuração primeiro")
	ErrMailboxExist = errors.New("já existe uma caixa com esse nome")
	ErrMailboxGone  = errors.New("essa caixa não existe")
)

// ValidLocalPart checks the name of a mailbox: lower case letters, digits, dot, hyphen and
// underscore, never starting or ending with a symbol. It is what ends up before the @, so no
// "+", quotes, spaces or controls.
func ValidLocalPart(s string) error {
	if len(s) < 1 || len(s) > 64 || !localRe.MatchString(s) || strings.Contains(s, "..") {
		return errors.New("nome da caixa inválido: use letras minúsculas, números, ponto, hífen ou sublinhado (ex.: contato, ana.silva)")
	}
	return nil
}

// ValidPassword checks the password of a mailbox.
func ValidPassword(p string) error {
	if len([]rune(p)) < 10 || len(p) > 128 {
		return errors.New("a senha precisa ter de 10 a 128 caracteres")
	}
	if strings.ContainsFunc(p, func(r rune) bool { return unicode.IsControl(r) }) {
		return errors.New("a senha não pode ter caracteres de controle")
	}
	return nil
}

func (c *Client) domainID(ctx context.Context, domain string) (string, error) {
	if err := validate.Domain(domain); err != nil || domain == "" {
		return "", fmt.Errorf("domínio inválido: %q", domain)
	}
	list, err := c.all(ctx, "Domain", map[string]any{"name": domain})
	if err != nil {
		return "", err
	}
	for _, d := range list {
		if d.str("name") == domain {
			return d.str("id"), nil
		}
	}
	return "", ErrNoDomain
}

// ListMailboxes returns the user accounts of the domain, ordered by name.
func (c *Client) ListMailboxes(ctx context.Context, domain string) ([]Mailbox, error) {
	id, err := c.domainID(ctx, domain)
	if err != nil {
		return nil, err
	}
	accts, err := c.all(ctx, "Account", map[string]any{"domainId": id})
	if err != nil {
		return nil, err
	}
	var out []Mailbox
	for _, a := range accts {
		if t := a.str("@type"); t != "" && t != "User" {
			continue
		}
		n := a.str("name")
		out = append(out, Mailbox{Name: n, Email: n + "@" + domain, Protected: n == "postmaster"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// CreateMailbox makes a user account with the given password. It refuses a name that exists.
func (c *Client) CreateMailbox(ctx context.Context, domain, local, password string) (Mailbox, error) {
	if err := errors.Join(ValidLocalPart(local), ValidPassword(password)); err != nil {
		return Mailbox{}, err
	}
	id, err := c.domainID(ctx, domain)
	if err != nil {
		return Mailbox{}, err
	}
	have, err := c.all(ctx, "Account", map[string]any{"domainId": id})
	if err != nil {
		return Mailbox{}, err
	}
	for _, a := range have {
		if a.str("name") == local || hasAliasNamed(a, local) {
			return Mailbox{}, ErrMailboxExist
		}
	}
	if _, err := c.create(ctx, "Account", userFields(local, id, password)); err != nil {
		return Mailbox{}, err
	}
	return Mailbox{Name: local, Email: local + "@" + domain, Protected: local == "postmaster"}, nil
}

// DeleteMailbox removes a user account and its messages. postmaster@ cannot be removed: the
// reports of DMARC and TLS-RPT go there.
func (c *Client) DeleteMailbox(ctx context.Context, domain, local string) error {
	if err := ValidLocalPart(local); err != nil {
		return err
	}
	if local == "postmaster" {
		return errors.New("a caixa postmaster@ não pode ser apagada: os relatórios de e-mail chegam nela")
	}
	id, err := c.domainID(ctx, domain)
	if err != nil {
		return err
	}
	accts, err := c.all(ctx, "Account", map[string]any{"domainId": id})
	if err != nil {
		return err
	}
	for _, a := range accts {
		if a.str("name") == local {
			if t := a.str("@type"); t != "" && t != "User" {
				return ErrMailboxGone
			}
			return c.destroy(ctx, "Account", a.str("id"))
		}
	}
	return ErrMailboxGone
}
