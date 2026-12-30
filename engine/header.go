package engine

import (
	"net"

	"google.golang.org/protobuf/proto"

	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/transport/internet"
	httpheader "github.com/xtls/xray-core/transport/internet/headers/http"
)

// The core sends the made-up HTTP header of a raw config on its own and what comes after it in a second packet. Without TLS some
// lines then find the hello to the site at the start of that packet, read its name and drop the connection: googlevideo.com never
// answers. Behind the header in the same packet they do not see it. So both leave in one write here.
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
}

func (c *joinedConn) Write(b []byte) (int, error) {
	if !c.below.on {
		return c.Conn.Write(b)
	}
	n, err := c.Conn.Write(b)
	c.below.on = false
	if err != nil {
		return n, err
	}
	all := c.below.held
	c.below.held = nil
	if _, err := c.below.Conn.Write(all); err != nil {
		return 0, err
	}
	return n, nil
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
