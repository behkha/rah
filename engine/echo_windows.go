package engine

import (
	"context"
	"errors"
	"net"
	"time"

	"golang.org/x/sys/windows"
)

// dialEcho opens the way for pings to one server over the given network card. Windows lets only programs with the rights of the system
// do that. So while the app tries configs without them, the helper sends its pings and hands it the answers.
func dialEcho(to net.IP, iface string) (net.Conn, error) {
	c, err := rawEcho(to, iface)
	if errors.Is(err, windows.WSAEACCES) && !journal.helper { // the helper would wait for itself
		return lentEcho(to, iface)
	}
	return c, err
}

func rawEcho(to net.IP, iface string) (net.Conn, error) {
	d := net.Dialer{}
	if iface != "" {
		ifi, err := net.InterfaceByName(iface)
		if err != nil {
			return nil, err
		}
		d.Control = bindTo(ifi.Index)
		if own := net.ParseIP(addrOn(ifi)); own != nil {
			d.LocalAddr = &net.IPAddr{IP: own} // or Windows takes the address of the virtual card
		}
	}
	c, err := d.Dial("ip4:icmp", to.String())
	if err != nil {
		return nil, err
	}
	ip := c.(*net.IPConn)
	ip.SetReadBuffer(4 << 20)
	ip.SetWriteBuffer(4 << 20)
	return ip, nil
}

func lentEcho(to net.IP, iface string) (net.Conn, error) {
	h, err := openHelper()
	if err != nil {
		return nil, err
	}
	near, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		h.close()
		return nil, err
	}
	near.SetReadBuffer(4 << 20)
	r, err := h.ask(context.Background(), request{Cmd: "pings", Addr: to.String(), Iface: iface, Port: near.LocalAddr().(*net.UDPAddr).Port}, 5*time.Second)
	if err != nil {
		near.Close()
		h.close()
		return nil, err
	}
	return &lent{near, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: r.Port}, h}, nil
}

// lent is the app's end of pings the helper sends. They end with the channel to it.
type lent struct {
	*net.UDPConn
	far *net.UDPAddr
	h   *helperLink
}

func (c *lent) Write(b []byte) (int, error) { return c.WriteToUDP(b, c.far) }

func (c *lent) Read(b []byte) (int, error) {
	for {
		n, from, err := c.ReadFromUDPAddrPort(b)
		if err != nil || from.Port() == uint16(c.far.Port) { // it listens on this computer alone
			return n, err
		}
	}
}

func (c *lent) Close() error {
	c.h.close()
	return c.UDPConn.Close()
}
