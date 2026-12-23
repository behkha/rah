package engine

import (
	"os/exec"
	"strings"
)

// otherVPN names another VPN app that is connected, if any.
func otherVPN() string {
	out, err := exec.Command("/usr/sbin/scutil", "--nc", "list").Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "(Connected)") {
			if p := strings.Split(l, `"`); len(p) > 2 && !strings.Contains(p[1], "Tailscale") { // Tailscale leaves other traffic alone
				return p[1]
			}
		}
	}
	return ""
}
