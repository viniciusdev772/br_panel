package docker

import (
	"bufio"
	"os"
	"strings"
)

// FromImages lists the images named by the FROM instructions of a Dockerfile, without stage
// aliases and `scratch`. It reads the file where the build runs: on the agent for an app built on
// another server, which sends the list back so the panel can decide on pulls and registry logins.
func FromImages(dockerfile string) []string {
	f, err := os.Open(dockerfile)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	stages := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 || !strings.EqualFold(fields[0], "FROM") {
			continue
		}
		fields = fields[1:]
		for len(fields) > 0 && strings.HasPrefix(fields[0], "--") {
			fields = fields[1:]
		}
		if len(fields) == 0 {
			continue
		}
		img := fields[0]
		external := !strings.EqualFold(img, "scratch") && !stages[strings.ToLower(img)]
		if len(fields) >= 3 && strings.EqualFold(fields[1], "AS") {
			stages[strings.ToLower(fields[2])] = true
		}
		if external {
			out = append(out, img)
		}
	}
	return out
}
