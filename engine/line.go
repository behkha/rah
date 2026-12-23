package engine

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Line is the physical connection the computer uses (Wi-Fi, cable, tethered phone), below any VPN.
type Line struct {
	Iface   string `json:"iface"`
	Index   int    `json:"index"`
	Gateway string `json:"gateway"`
	IP      string `json:"ip"`
	Kind    string `json:"kind"` // wifi, cable, mobile
	Router  string `json:"-"`    // the gateway's hardware address, when the system knows it
}

var errNoLine = errors.New("this computer has no network connection")

// Same says whether two readings are the same connection to the same place.
func (l Line) Same(o Line) bool {
	return l.Iface == o.Iface && l.Gateway == o.Gateway && l.IP == o.IP && (l.Router == o.Router || l.Router == "" || o.Router == "")
}

// Dial connects straight over the physical line, past any VPN that is on (this app's own included).
func (l Line) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second, Control: bindTo(l.Index)}
	return d.DialContext(ctx, network, addr)
}

// addrOn returns the interface's first usable IPv4 address.
func addrOn(ifi *net.Interface) string {
	addrs, _ := ifi.Addrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && !p.Addr().IsLinkLocalUnicast() {
			return p.Addr().String()
		}
	}
	return ""
}
