package engine

import (
	"net"
	"slices"

	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// On Windows the core sets the name server on its own network card and keeps other programs from asking elsewhere.
func useNameServer(string) (func(), error) { return func() {}, nil }

func forgetNameServer() {}

// ownNameServers are the ones set for the physical line, by the router or by hand, below any VPN.
func ownNameServers(line Line) (out []string) {
	luid, err := winipcfg.LUIDFromIndex(uint32(line.Index))
	if err != nil {
		return nil
	}
	list, err := luid.DNS()
	if err != nil {
		return nil
	}
	for _, a := range list {
		if a.Is4() && !a.IsLoopback() {
			out = append(out, a.String())
		}
	}
	return out
}

// asksRah says whether the system asks Rah for names: whether the virtual card has its address. The core keeps programs from asking on any
// other card.
func asksRah() bool {
	card, err := net.InterfaceByName(tunName)
	if err != nil {
		return false
	}
	return slices.Contains(ownNameServers(Line{Index: card.Index}), tunDNS)
}
