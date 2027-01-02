package engine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
)

// Some lines drop three in ten packets sent to content networks, or everything sent to a server once the connection stands. Pings to
// the same server all arrive, of any size and at the line's full speed. So a config can travel inside them: the packets of Hysteria2
// are the contents of pings, and the server's come back as the contents of the answers. The core calls it "xicmp", and its server is
// at the other end.
//
// Its client is not used. It does not stay on the network card it is told, so its pings would come back in over the virtual one. And a
// Mac keeps only five packets waiting for a program that does not ask for more: downloads ran at 25 Mbit/s instead of 118.

// echoMark among an outbound's socket settings asks for pings. Nothing else here sets a mark, and only Linux knows one.
const echoMark = 0x52616821

type echoDialer struct{ internet.SystemDialer }

func init() { internet.UseAlternativeSystemDialer(echoDialer{&internet.DefaultSystemDialer{}}) }

func (d echoDialer) Dial(ctx context.Context, from xnet.Address, to xnet.Destination, opt *internet.SocketConfig) (net.Conn, error) {
	if opt != nil && opt.Mark == lookupMark {
		return dialLookups(to.Address.String(), opt.Interface)
	}
	if opt == nil || opt.Mark != echoMark {
		return d.SystemDialer.Dial(ctx, from, to, opt)
	}
	if !to.Address.Family().IsIPv4() {
		return nil, errors.New("inside pings only servers with an IPv4 address can be reached")
	}
	raw, err := dialEcho(to.Address.IP(), opt.Interface)
	if err != nil {
		return nil, err
	}
	c := &echoConn{Conn: raw, server: &net.UDPAddr{IP: to.Address.IP(), Port: int(to.Port)}}
	var id [2]byte
	rand.Read(id[:])
	rand.Read(c.me[:])
	c.id = binary.BigEndian.Uint16(id[:])
	return &xnet.PacketConnWrapper{PacketConn: c, Dest: c.server}, nil
}

const (
	echoRequest = 8
	echoReply   = 0
	echoHead    = 8         // kind, code, checksum, number of the sender, number of the ping
	echoMost    = 4096 + 60 // the largest packet the core makes, with the header the system may leave in front
)

// echoConn is a way to one server and back inside pings.
type echoConn struct {
	net.Conn // whole pings, to and from that server only
	server   net.Addr
	id       uint16  // on all pings of this connection: the system hands over the answers other programs get as well
	me       [8]byte // in front of the contents: the server knows its clients by it, also when many share one address
	seq      atomic.Uint32
	in       sync.Mutex
	got      [echoMost]byte
}

var echoRoom = sync.Pool{New: func() any { return new([echoMost]byte) }}

func (c *echoConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	n := echoHead + len(c.me) + len(p)
	if n > echoMost {
		return 0, errors.New("too large for a ping")
	}
	room := echoRoom.Get().(*[echoMost]byte)
	defer echoRoom.Put(room)
	b := room[:n]
	b[0], b[1], b[2], b[3] = echoRequest, 0, 0, 0
	binary.BigEndian.PutUint16(b[4:], c.id)
	binary.BigEndian.PutUint16(b[6:], uint16(c.seq.Add(1)))
	copy(b[echoHead:], c.me[:])
	copy(b[echoHead+len(c.me):], p)
	binary.BigEndian.PutUint16(b[2:], checksum(b))
	if _, err := c.Conn.Write(b); errors.Is(err, net.ErrClosed) {
		return 0, err
	}
	return len(p), nil // any other error is about this packet alone, a full queue for example. It counts as lost on the way
}

func (c *echoConn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.in.Lock()
	defer c.in.Unlock()
	for {
		n, err := c.Conn.Read(c.got[:])
		if errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, nil, err
		} else if err != nil {
			time.Sleep(10 * time.Millisecond) // the card is away for a moment. If it stays away QUIC gives up
			continue
		}
		b := bare(c.got[:n])
		if len(b) <= echoHead || b[0] != echoReply || binary.BigEndian.Uint16(b[4:]) != c.id {
			continue
		}
		if b = b[echoHead:]; len(b) >= len(c.me) && [8]byte(b) == c.me {
			continue // the far end's system answered as well and sent the ping's own contents back
		}
		return copy(p, b), c.server, nil
	}
}

// bare is the ping without the header of the packet it came in, which some systems leave in front.
func bare(b []byte) []byte {
	if len(b) >= 20 && b[0]>>4 == 4 {
		return b[min(len(b), int(b[0]&15)*4):]
	}
	return b
}

func checksum(b []byte) uint16 {
	var sum uint32
	for ; len(b) >= 2; b = b[2:] {
		sum += uint32(b[0])<<8 | uint32(b[1])
	}
	if len(b) == 1 {
		sum += uint32(b[0]) << 8
	}
	sum = sum>>16 + sum&0xffff
	return ^uint16(sum + sum>>16)
}

// lendEcho sends and receives pings for a program that may not: what comes from its port on this computer goes to the server, and the
// answers go back to that port. Nothing but pings leaves, and nothing from another port.
func lendEcho(to, iface string, port int) (own int, end func(), err error) {
	ip, err := netip.ParseAddr(to)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || port < 1024 || port > 65535 { // not to everybody on the network at once
		return 0, nil, errors.New("there is no such server")
	}
	out, err := dialEcho(ip.AsSlice(), iface)
	if err != nil {
		return 0, nil, err
	}
	near, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		out.Close()
		return 0, nil, err
	}
	near.SetReadBuffer(4 << 20)
	end = func() { out.Close(); near.Close() }
	carry := func(from, to net.Conn, fits func([]byte) bool) {
		defer end()
		for b := make([]byte, echoMost); ; {
			n, err := from.Read(b)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err == nil && fits(b[:n]) { // an error is about a single packet: the program is not listening yet, the card is away
				to.Write(b[:n])
			} else if err != nil {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
	go carry(near, out, func(b []byte) bool { return len(b) > echoHead && b[0] == echoRequest && b[1] == 0 })
	go carry(out, near, func([]byte) bool { return true })
	return near.LocalAddr().(*net.UDPAddr).Port, end, nil
}
