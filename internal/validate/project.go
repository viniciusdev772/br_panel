package validate

import (
	"errors"
	"fmt"
	"unicode"
	"unicode/utf8"
)

// Limits of the free text of a project (runes, not bytes).
const (
	MaxProjectTitle       = 60
	MaxProjectDescription = 300
)

// ProjectName checks the name of a project: the rule of app and database names (it is used in
// URLs and in the CLI), but projects have their own name space.
func ProjectName(n string) error {
	if !nameRe.MatchString(n) {
		return errors.New("nome de projeto inválido: use 2-32 caracteres (a-z, 0-9, -), começando com letra")
	}
	return nil
}

// ProjectTitle checks the optional display title of a project (one line).
func ProjectTitle(s string) error { return projectText("título", s, MaxProjectTitle, false) }

// ProjectDescription checks the optional description of a project. Line breaks are allowed; other
// control characters are not.
func ProjectDescription(s string) error {
	return projectText("descrição", s, MaxProjectDescription, true)
}

func projectText(label, s string, limit int, multiline bool) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s do projeto: o texto não é UTF-8 válido", label)
	}
	if n := utf8.RuneCountInString(s); n > limit {
		return fmt.Errorf("%s do projeto: no máximo %d caracteres (tem %d)", label, limit, n)
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r') {
			continue
		}
		// Format characters (bidi overrides, zero-width) would let one text pass for another.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%s do projeto: caracteres de controle não são aceitos", label)
		}
	}
	return nil
}
