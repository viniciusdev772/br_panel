package templates

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Host is what the install knows about the server an app goes to. Zero values are unknown and are
// not judged: a server that does not answer lets the install go on.
type Host struct {
	MemMB int    // total memory, in MB
	Cores int    // processor cores
	Arch  string // amd64, arm64
}

// MemSlackMB is how much less memory than an option asks the server may report and still count:
// a "4 GB" plan shows about 3.6 to 3.9 GB, because the kernel keeps part of it.
const MemSlackMB = 512

// ChecksHost reports whether the install depends on the server it goes to: a processor list, an
// image per processor, KVM, or options with requirements (CheckFit).
func (t Template) ChecksHost() bool {
	if t.Docker == nil {
		return false
	}
	if len(t.Docker.Arch) > 0 || len(t.Docker.ImageByArch) > 0 || t.NeedsKVM() {
		return true
	}
	return slices.ContainsFunc(t.Fields, func(f Field) bool {
		return slices.ContainsFunc(f.Choices, func(c Choice) bool { return c.MemMB > 0 || c.Cores > 0 || len(c.Arch) > 0 })
	})
}

// answer is the value a choice question gets for these answers: the given one or the default.
func (f Field) answer(answers map[string]string) string {
	if v := strings.TrimSpace(answers[f.Key]); v != "" {
		return v
	}
	return f.Default
}

// choiceOf is the option the answers pick in f (false when the value is not one of them).
func (f Field) choiceOf(answers map[string]string) (Choice, bool) {
	v := f.answer(answers)
	for _, c := range f.Choices {
		if c.Value == v {
			return c, true
		}
	}
	return Choice{}, false
}

// Fits reports whether the option can work on h.
func (c Choice) Fits(h Host) bool {
	return (c.MemMB == 0 || h.MemMB == 0 || c.MemMB <= h.MemMB+MemSlackMB) &&
		(c.Cores == 0 || h.Cores == 0 || c.Cores <= h.Cores) &&
		(len(c.Arch) == 0 || h.Arch == "" || slices.Contains(c.Arch, h.Arch))
}

// CheckFit refuses answers that cannot work on the server, in words a person can act on: an
// option that needs more memory or cores than the server has, or that does not exist for its
// processor, and a resource answer (Largest) smaller than what the other answers need (Windows 11
// with 2 GB). The install form already greys these out; this keeps the CLI and the assistant
// honest too.
func (t Template) CheckFit(answers map[string]string, h Host) error {
	need, needBy := 0, ""
	for _, f := range t.Fields {
		if f.KindOf() != FieldChoice {
			continue
		}
		c, ok := f.choiceOf(answers)
		if !ok {
			continue // not one of the options: the answers check says so
		}
		switch {
		case c.MemMB > 0 && h.MemMB > 0 && c.MemMB > h.MemMB+MemSlackMB:
			return fmt.Errorf("%s: \"%s\" precisa de um servidor com pelo menos %s de memória, e este tem %s. Escolha uma opção mais leve",
				f.Label, c.Label, MemText(c.MemMB), MemText(h.MemMB))
		case c.Cores > 0 && h.Cores > 0 && c.Cores > h.Cores:
			return fmt.Errorf("%s: \"%s\" precisa de %d núcleos, e este servidor tem %d. Escolha menos núcleos", f.Label, c.Label, c.Cores, h.Cores)
		case len(c.Arch) > 0 && h.Arch != "" && !slices.Contains(c.Arch, h.Arch):
			return fmt.Errorf("%s: \"%s\" não existe para o processador deste servidor (%s). Escolha outra opção", f.Label, c.Label, h.Arch)
		}
		if !f.Largest && c.MemMB > need {
			need, needBy = c.MemMB, c.Label
		}
	}
	for _, f := range t.Fields {
		if !f.Largest || need == 0 {
			continue
		}
		c, ok := f.choiceOf(answers)
		if !ok || c.MemMB == 0 || c.MemMB >= need {
			continue
		}
		for _, o := range f.Choices {
			if o.MemMB >= need {
				return fmt.Errorf("%s: \"%s\" é pouco para %s; escolha pelo menos \"%s\"", f.Label, c.Label, needBy, o.Label)
			}
		}
	}
	return nil
}

// MemText writes an amount of memory in MB the way people read it ("512 MB", "4 GB", "3,5 GB").
func MemText(mb int) string {
	if mb < 1024 {
		return strconv.Itoa(mb) + " MB"
	}
	gb := float64(mb) / 1024
	s := strconv.FormatFloat(gb, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return strings.Replace(s, ".", ",", 1) + " GB"
}
