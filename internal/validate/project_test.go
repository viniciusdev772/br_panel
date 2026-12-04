package validate

import (
	"strings"
	"testing"
)

func TestProjectName(t *testing.T) {
	for _, s := range []string{"loja", "loja-2", "ab", strings.Repeat("a", 32)} {
		if err := ProjectName(s); err != nil {
			t.Errorf("%q deveria ser válido: %v", s, err)
		}
	}
	for _, s := range []string{
		"", "a", "Loja", "1loja", "-loja", "loja_x", "loja.x", "../x", "a/b", "loja x", "loja\n", "loja;rm -rf /",
		"$(id)", "`id`", "loja%2f", "lója", strings.Repeat("a", 33), "loja\x00",
	} {
		if ProjectName(s) == nil {
			t.Errorf("%q deveria ser inválido", s)
		}
	}
}

func TestProjectText(t *testing.T) {
	for _, s := range []string{"", "Loja da Ana", "Café & Cia — produção", strings.Repeat("é", MaxProjectTitle)} {
		if err := ProjectTitle(s); err != nil {
			t.Errorf("título %q deveria ser válido: %v", s, err)
		}
	}
	for _, s := range []string{
		strings.Repeat("a", MaxProjectTitle+1), "linha\nquebrada", "tab\taqui", "nulo\x00", "esc\x1b[31m",
		"bidi‮evil", "zero​width", "\xff\xfe",
	} {
		if ProjectTitle(s) == nil {
			t.Errorf("título %q deveria ser inválido", s)
		}
	}
	for _, s := range []string{"", "Site e API da loja.\nBanco principal: pg.", strings.Repeat("ã", MaxProjectDescription)} {
		if err := ProjectDescription(s); err != nil {
			t.Errorf("descrição %q deveria ser válida: %v", s, err)
		}
	}
	for _, s := range []string{strings.Repeat("a", MaxProjectDescription+1), "nulo\x00", "esc\x1b]0;x\x07", "bidi‮", "\xc3"} {
		if ProjectDescription(s) == nil {
			t.Errorf("descrição %q deveria ser inválida", s)
		}
	}
}
