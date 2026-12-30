package engine

import (
	"bytes"
	"encoding/binary"
	"net"

	"google.golang.org/protobuf/proto"

	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/transport/internet"
	httpheader "github.com/xtls/xray-core/transport/internet/headers/http"
)

// The core sends the made-up HTTP header of a raw config on its own and what comes after it in a second packet. Without TLS some
// lines then find the hello to the site at the start of that packet, read its name and drop the connection: googlevideo.com never
// answers. Behind the header in the same packet they do not see it. So both leave in one write here. Chrome's hello needs two
// packets all the same, and a name in the second one is found again. These lines look at each packet alone, so the name is cut in two.
func init() {
	kind := serial.GetMessageType((*httpheader.Config)(nil))
	core, ok := internet.Headers[kind]
	if !ok {
		panic("the core changed how it makes HTTP headers")
	}
	build := core.Build
	core.Build = func(m proto.Message) (internet.ConnectionAuthenticator, error) {
		a, err := build(m)
		if err != nil {
			return nil, err
		}
		return joinedHeader{a}, nil
	}
	internet.Headers[kind] = core
}

type joinedHeader struct {
	internet.ConnectionAuthenticator
}

func (h joinedHeader) Client(c net.Conn) net.Conn {
	g := &holding{Conn: c, on: true}
	return &joinedConn{Conn: h.ConnectionAuthenticator.Client(g), below: g}
}

// joinedConn is the core's connection, which puts the header before the first write, on top of one that holds back what that makes.
type joinedConn struct {
	net.Conn
	below *holding
	hello greeting
}

func (c *joinedConn) Write(b []byte) (int, error) {
	if c.hello.over {
		return c.Conn.Write(b)
	}
	all := b
	if c.below.on {
		_, err := c.Conn.Write(b)
		c.below.on = false
		if err != nil {
			return 0, err
		}
		all, c.below.held = c.below.held, nil
	}
	head, sent := len(all)-len(b), 0
	if at := c.hello.cut(all); at > 0 {
		n, err := c.below.Conn.Write(all[:at])
		if err != nil {
			return max(n-head, 0), err
		}
		all, sent = all[at:], n
	}
	n, err := c.below.Conn.Write(all)
	return max(sent+n-head, 0), err
}

// greeting follows the start of a connection until the name in its TLS hello has gone out.
type greeting struct {
	seen   []byte // the hello so far
	writes int
	over   bool
}

// cut says where to divide b so that the site's name ends up in two packets, 0 for not at all.
func (g *greeting) cut(b []byte) int {
	g.writes++
	gone, start := len(g.seen), 0
	if gone == 0 {
		if start = helloIn(b); start < 0 {
			g.over = g.writes > 1 // the first write has no hello when the program was slow to send it
			return 0
		}
	}
	g.seen = append(g.seen, b[start:]...)
	at, known := nameCut(g.seen)
	if known || len(g.seen) >= 5+int(binary.BigEndian.Uint16(g.seen[3:])) {
		g.over, g.seen = true, nil
		if at > gone {
			return start + at - gone
		}
	}
	return 0
}

// helloIn finds the start of a TLS hello, a record that holds exactly one, or gives -1.
func helloIn(b []byte) int {
	for i := 0; i+9 <= len(b); i++ {
		if b[i] == 22 && b[i+1] == 3 && b[i+5] == 1 && b[i+6] == 0 &&
			binary.BigEndian.Uint16(b[i+3:]) == binary.BigEndian.Uint16(b[i+7:])+4 {
			return i
		}
	}
	return -1
}

// nameCut finds the middle of the last but one part of the site's name, "google|video.com", in a hello of which the end may
// still be missing.
func nameCut(b []byte) (at int, known bool) {
	i := 9 + 2 + 32                       // record and message, version, random
	for _, size := range []int{1, 2, 1} { // session, ciphers, compression: each a length and that many bytes
		if i+size > len(b) {
			return 0, false
		}
		n := int(b[i])
		if size == 2 {
			n = n<<8 | int(b[i+1])
		}
		i += size + n
	}
	for i += 2; i+4 <= len(b); {
		kind, n := binary.BigEndian.Uint16(b[i:]), int(binary.BigEndian.Uint16(b[i+2:]))
		i += 4
		if kind != 0 { // not the name
			i += n
			continue
		}
		if i += 5; n < 6 {
			return 0, true
		}
		if i+n-5 > len(b) {
			return 0, false
		}
		name := b[i : i+n-5]
		end := bytes.LastIndexByte(name, '.')
		if end < 1 {
			end = len(name)
		}
		from := bytes.LastIndexByte(name[:end], '.') + 1
		return i + (from+end)/2, true
	}
	return 0, false
}

// holding keeps what is written to it while it is on.
type holding struct {
	net.Conn
	on   bool
	held []byte
}

func (g *holding) Write(b []byte) (int, error) {
	if g.on {
		g.held = append(g.held, b...)
		return len(b), nil
	}
	return g.Conn.Write(b)
}
