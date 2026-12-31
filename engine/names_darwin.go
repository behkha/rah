package engine

import (
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const dnsKey = "State:/Network/Service/rah/DNS"

// useNameServer makes the far end of the card the computer's name server while the whole-computer tunnel is up. The entry
// lives in the system's running state, not in the saved settings: a restart clears it even if the app never gets to.
func useNameServer(card string) (undo func(), err error) {
	addr := tunDNS
	for range 5 { // right after a disconnect the card before may still hold the pair
		if err = pairForNames(card); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		addr = "172.19.0.1" // the pair for traffic. There only ownWay keeps lookups from getting lost
		note("helper: names share the address of all other traffic: %v", err)
	}
	err = scutil("d.init", "d.add ServerAddresses * "+addr, "d.add SupplementalMatchDomains * \"\"", "d.add SearchOrder # 1", "set "+dnsKey)
	if err != nil {
		return nil, err
	}
	flushNames()
	return func() { scutil("remove " + dnsKey); flushNames() }, nil
}

// pairForNames gives the card its second pair of addresses, which the core does only on Windows, and looks whether the
// system will ask from it.
func pairForNames(card string) error {
	if out, err := exec.Command("/sbin/ifconfig", card, "inet", nameSide, tunDNS, "netmask", "255.255.255.252", "alias").CombinedOutput(); err != nil {
		return fmt.Errorf("ifconfig: %s", strings.TrimSpace(string(out)))
	}
	c, err := net.Dial("udp4", tunDNS+":53") // sends nothing, only picks the way
	if err != nil {
		return err
	}
	defer c.Close()
	if from := c.LocalAddr().(*net.UDPAddr).IP.String(); from != nameSide {
		return fmt.Errorf("the system would ask from %s", from)
	}
	return nil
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

// asksRah says whether the system asks Rah for names: whether its entry comes first among those that are for every name.
func asksRah() bool {
	text, err := exec.Command("/usr/sbin/scutil", "--dns").Output()
	if err != nil {
		return false
	}
	all, _, _ := strings.Cut(string(text), "(for scoped queries)")
	for _, block := range strings.Split(all, "resolver #")[1:] {
		if strings.Contains(block, "\n  domain ") { // only for the names of one network, as Tailscale has it
			continue
		}
		return strings.Contains(block, " : "+tunDNS+"\n") || strings.Contains(block, " : 172.19.0.1\n") // see useNameServer
	}
	return false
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
