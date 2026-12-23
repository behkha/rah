package engine

import (
	"encoding/binary"
	"math/bits"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const (
	ipUnicastIf   = 31 // IP_UNICAST_IF
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF
)

// CurrentLine finds the physical connection with the best default route. Tunnels (this app's own, WireGuard, Tailscale,
// TAP drivers) also add default routes; those are skipped.
func CurrentLine() (Line, error) {
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return Line{}, err
	}
	var best Line
	bestScore := ^uint32(0)
	for i := range routes {
		r := &routes[i]
		if r.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		row, err := r.InterfaceLUID.Interface()
		if err != nil || row.OperStatus != winipcfg.IfOperStatusUp || isTunnel(row) {
			continue
		}
		ifi, err := net.InterfaceByIndex(int(r.InterfaceIndex))
		if err != nil {
			continue
		}
		l := Line{Iface: ifi.Name, Index: ifi.Index, Gateway: r.NextHop.Addr().String(), IP: addrOn(ifi), Kind: "cable"}
		if l.IP == "" {
			continue
		}
		switch row.Type {
		case winipcfg.IfTypeIEEE80211:
			l.Kind = "wifi"
		case 243, 244: // mobile broadband
			l.Kind = "mobile"
		}
		score := r.Metric
		if ip, err := r.InterfaceLUID.IPInterface(windows.AF_INET); err == nil {
			score += ip.Metric
		}
		if score < bestScore {
			best, bestScore = l, score
		}
	}
	if best.Iface == "" {
		return Line{}, errNoLine
	}
	best.Router = routerOf(best)
	return best, nil
}

var sendARP = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("SendARP")

// routerOf asks for the gateway's hardware address; the system answers from its table of neighbours when it can.
func routerOf(l Line) string {
	gw, err := netip.ParseAddr(l.Gateway)
	if err != nil || !gw.Is4() {
		return ""
	}
	b := gw.As4()
	var mac [8]byte
	size := uint32(len(mac))
	r, _, _ := sendARP.Call(uintptr(binary.LittleEndian.Uint32(b[:])), 0, uintptr(unsafe.Pointer(&mac)), uintptr(unsafe.Pointer(&size)))
	if r != 0 || size != 6 {
		return ""
	}
	return net.HardwareAddr(mac[:6]).String()
}

func isTunnel(row *winipcfg.MibIfRow2) bool {
	switch row.Type {
	case winipcfg.IfTypeEthernetCSMACD, winipcfg.IfTypeIEEE80211, 243, 244:
	default:
		return true
	}
	d := strings.ToLower(row.Description())
	for _, w := range []string{"wintun", "wireguard", "tailscale", "tap-windows", "openvpn", "tunnel", "vpn"} {
		if strings.Contains(d, w) {
			return true
		}
	}
	return false
}

func bindTo(index int) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		var err error
		ctl := c.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				err = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, ipv6UnicastIf, index)
			} else { // the IPv4 option wants the index in network byte order
				err = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, int(int32(bits.ReverseBytes32(uint32(index)))))
			}
		})
		if ctl != nil {
			return ctl
		}
		return err
	}
}
