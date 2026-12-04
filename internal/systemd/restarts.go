package systemd

import (
	"strconv"
	"strings"
)

// ParseRestarts reads the output of `systemctl show -p Id -p NRestarts u1 u2 …` (one block of
// KEY=VALUE lines per unit, blocks separated by an empty line) into the restart count of each unit.
func ParseRestarts(out string) map[string]uint64 {
	res := map[string]uint64{}
	var id string
	var n uint64
	has := false
	flush := func() {
		if id != "" && has {
			res[id] = n
		}
		id, n, has = "", 0, false
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "Id":
			id = v
		case "NRestarts":
			if x, err := strconv.ParseUint(v, 10, 64); err == nil {
				n, has = x, true
			}
		}
	}
	flush()
	return res
}

// Restarts asks systemd, in one call for all units, how many times each was restarted
// automatically since it was last started by hand (NRestarts). A unit systemd does not answer
// for is left out of the map.
func Restarts(units []string) map[string]uint64 {
	if len(units) == 0 {
		return nil
	}
	args := append([]string{"show", "-p", "Id", "-p", "NRestarts"}, units...)
	out, err := Ctl(args...)
	if err != nil && out == "" {
		return nil
	}
	return ParseRestarts(out)
}
