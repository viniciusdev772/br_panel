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
