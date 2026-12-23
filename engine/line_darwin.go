package engine

import (
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// CurrentLine finds the physical connection with a default route. VPNs add their own default route on utun or
// ipsec interfaces; those are skipped.
func CurrentLine() (Line, error) {
	rib, err := route.FetchRIB(syscall.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return Line{}, err
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return Line{}, err
	}
	var found, scoped Line
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Flags&unix.RTF_UP == 0 || rm.Flags&unix.RTF_GATEWAY == 0 || len(rm.Addrs) <= unix.RTAX_NETMASK {
			continue
		}
		dst, ok := rm.Addrs[unix.RTAX_DST].(*route.Inet4Addr)
		if !ok || dst.IP != [4]byte{} {
			continue
		}
		if mask, ok := rm.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr); ok && mask.IP != [4]byte{} {
			continue
		}
		gw, ok := rm.Addrs[unix.RTAX_GATEWAY].(*route.Inet4Addr)
		if !ok {
			continue
		}
		ifi, err := net.InterfaceByIndex(rm.Index)
		if err != nil || ifi.Flags&net.FlagPointToPoint != 0 || ifi.Flags&net.FlagUp == 0 {
			continue
		}
		l := Line{Iface: ifi.Name, Index: ifi.Index, Gateway: netip.AddrFrom4(gw.IP).String(), IP: addrOn(ifi)}
		if l.IP == "" {
			continue
		}
		// A default route scoped to its interface is a secondary one, or the real line below a VPN.
		if rm.Flags&unix.RTF_IFSCOPE == 0 {
			if found.Iface == "" {
				found = l
			}
		} else if scoped.Iface == "" {
			scoped = l
		}
	}
	if found.Iface == "" {
		found = scoped
	}
	if found.Iface == "" {
		return Line{}, errNoLine
	}
	found.Kind = portKind(found.Iface)
	return found, nil
}

var (
	kindMu sync.Mutex
	kinds  = map[string]string{}
)

// portKind asks once per interface what the hardware port is called ("Wi-Fi", "iPhone USB", "USB 10/100 LAN").
func portKind(iface string) string {
	kindMu.Lock()
	defer kindMu.Unlock()
	if k, ok := kinds[iface]; ok {
		return k
	}
	kind := "cable"
	out, err := exec.Command("/usr/sbin/networksetup", "-listallhardwareports").Output()
	if err != nil {
		return kind
	}
	port := ""
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "Hardware Port: "); ok {
			port = p
		} else if d, ok := strings.CutPrefix(line, "Device: "); ok && d == iface {
			switch {
			case port == "Wi-Fi":
				kind = "wifi"
			case strings.Contains(port, "iPhone") || strings.Contains(port, "Android") || strings.Contains(port, "Modem"):
				kind = "mobile"
			}
		}
	}
	kinds[iface] = kind
	return kind
}

func bindTo(index int) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		var err error
		ctl := c.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
			} else {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
			}
		})
		if ctl != nil {
			return ctl
		}
		return err
	}
}
