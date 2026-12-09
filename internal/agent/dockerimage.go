package agent

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// releaseRe is a release image of the panel (brpanel/<app>:r<seq>), which only exists locally.
var releaseRe = regexp.MustCompile(`^brpanel/[a-z0-9][a-z0-9-]{0,62}:r[0-9]{1,9}$`)

// releaseImageOK accepts a release image of the panel or a valid registry reference.
func releaseImageOK(img string) error {
	if strings.HasPrefix(img, "brpanel/") {
		if !releaseRe.MatchString(img) {
			return fmt.Errorf("imagem inválida: %q", img)
		}
		return nil
	}
	return validate.ImageRef(img, "")
}

// panelReleaseRefOK accepts only a release image strictly inside the panel's brpanel/<app>:rN
// namespace and returns the app name.
func panelReleaseRefOK(ref string) (string, error) {
	if !releaseRe.MatchString(ref) {
		return "", fmt.Errorf("referência fora do namespace de versões do painel: %q", ref)
	}
	rest := strings.TrimPrefix(ref, "brpanel/")
	app, _, ok := strings.Cut(rest, ":")
	if !ok || app == "" {
		return "", fmt.Errorf("referência de imagem inválida: %q", ref)
	}
	if err := validate.ImageRef(ref, app); err != nil {
		return "", err
	}
	return app, nil
}
