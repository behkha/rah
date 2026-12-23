package engine

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

const dnsKey = "State:/Network/Service/rah/DNS"

// useNameServer makes addr the computer's name server while the whole-computer tunnel is up. The entry lives in the
// system's running state, not in the saved settings: a restart clears it even if the app never gets to.
func useNameServer(addr string) (undo func(), err error) {
	err = scutil("d.init", "d.add ServerAddresses * "+addr, "d.add SupplementalMatchDomains * \"\"", "d.add SearchOrder # 1", "set "+dnsKey)
	if err != nil {
		return nil, err
	}
	flushNames()
	return func() { scutil("remove " + dnsKey); flushNames() }, nil
}

// forgetNameServer removes the entry a crashed run may have left.
func forgetNameServer() { scutil("remove " + dnsKey) }

// ownNameServers are the ones set for the physical line, by the router or by hand, below any VPN.
func ownNameServers(line Line) (out []string) {
	text, err := exec.Command("/usr/sbin/scutil", "--dns").Output()
	if err != nil {
		return nil
	}
	_, scoped, _ := strings.Cut(string(text), "(for scoped queries)")
	for _, block := range strings.Split(scoped, "resolver #") {
		if !strings.Contains(block, "("+line.Iface+")") {
			continue
		}
		for _, l := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(l, " : "); ok && strings.Contains(k, "nameserver[") {
				if v = strings.TrimSpace(v); isIP(v) && !strings.Contains(v, ":") && !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

func scutil(lines ...string) error {
	c := exec.Command("/usr/sbin/scutil")
	c.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\nquit\n")
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("setting the name server: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func flushNames() {
	exec.Command("/usr/bin/dscacheutil", "-flushcache").Run()
	exec.Command("/usr/bin/killall", "-HUP", "mDNSResponder").Run()
}
