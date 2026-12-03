package dbengine

import (
	"fmt"
	"os"
	"strings"
)

// listensOnAllIPv4 reports whether some process listens on 0.0.0.0:port,
// reading /proc/net/tcp so the test does not depend on iproute2 (`ss`) being
// installed in the container.
func listensOnAllIPv4(port int) bool {
	b, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return false
	}
	want := fmt.Sprintf("00000000:%04X", port)
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		// f[1] = local address, f[3] = state (0A = LISTEN)
		if len(f) > 3 && f[1] == want && f[3] == "0A" {
			return true
		}
	}
	return false
}
