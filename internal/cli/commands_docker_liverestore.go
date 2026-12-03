package cli

import "net/url"

func init() { handlers["docker live-restore"] = cmdDockerLiveRestore }

// cmdDockerLiveRestore turns live-restore on or off in daemon.json (POST /docker/daemon,
// action=live-restore): the Engine reloads it without stopping a container.
func cmdDockerLiveRestore(x *call) error {
	var on string
	switch x.pos[0] {
	case "on", "ligar", "1":
		on = "1"
	case "off", "desligar", "0":
		on = "0"
	default:
		return usageErr(x.cmd, "use on ou off")
	}
	msg, _, err := x.c.act("POST", "/docker/daemon", url.Values{"action": {"live-restore"}, "on": {on}})
	if err != nil {
		return err
	}
	x.ok(dash(msg))
	return nil
}
