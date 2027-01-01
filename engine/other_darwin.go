package engine

import (
	"os/exec"
	"regexp"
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

// languages are the ones the person has chosen, the first one first. Browsers tell every site, all of them or the first.
func languages() []string {
	out, _ := exec.Command("/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
	return languageCode.FindAllString(string(out), -1) // ( "en-US", "fa-IR" )
}

var languageCode = regexp.MustCompile(`[A-Za-z]{2,3}(-[A-Za-z0-9]+)*`)
