package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	xlog "github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all" // every protocol and transport the links can name
)

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// The core prints notices about old transports to standard output; the app has its own messages.
type quiet struct{}

func (quiet) Handle(xlog.Message) {}

func init() { xlog.RegisterHandler(quiet{}) }

// Tunnel is one running copy of the core, used from inside this program without opening a local port.
type Tunnel struct {
	inst *core.Instance
}

// caught turns a crash inside the core's own code into an error. Links come from anywhere, and some odd values make it
// fall over while it reads its config.
func caught(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("the core cannot use this config (%v)", r)
	}
}

// startCore runs the core with a JSON-shaped config.
func startCore(cfg obj) (inst *core.Instance, err error) {
	defer caught(&err)
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	pb, err := serial.LoadJSONConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the core refused the config: %w", err)
	}
	inst, err = core.New(pb)
	if err != nil {
		return nil, fmt.Errorf("the core did not start: %w", err)
	}
	if err := inst.Start(); err != nil {
		inst.Close()
		return nil, fmt.Errorf("the core did not start: %w", err)
	}
	return inst, nil
}

// OpenTunnel starts a core that sends everything through one route, bound to iface.
func OpenTunnel(r Route, iface string) (*Tunnel, error) {
	inst, err := startCore(obj{"log": obj{"loglevel": "none"}, "outbounds": r.outbounds("proxy", iface)})
	if err != nil {
		return nil, err
	}
	return &Tunnel{inst: inst}, nil
}

func (t *Tunnel) Close() { t.inst.Close() }

// Dial opens a connection through the tunnel. The name goes to the server unresolved.
func (t *Tunnel) Dial(ctx context.Context, _, addr string) (net.Conn, error) {
	return dialThrough(ctx, t.inst, addr)
}

func dialThrough(ctx context.Context, inst *core.Instance, addr string) (net.Conn, error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return nil, err
	}
	// The core ties the connection's life to this context, so it must outlast the dial.
	life, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c, err := core.Dial(life, inst, xnet.TCPDestination(xnet.ParseAddress(host), xnet.Port(port)))
	if err != nil {
		cancel()
		return nil, err
	}
	return &tunnelConn{Conn: c, cancel: cancel}, nil
}

type tunnelConn struct {
	net.Conn
	cancel context.CancelFunc
}

func (c *tunnelConn) Close() error {
	err := c.Conn.Close()
	c.cancel()
	return err
}

// httpClient makes a client over dial. fresh opens a new connection for every request.
func httpClient(dial dialFunc, fresh bool, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{DialContext: dial, DisableKeepAlives: fresh,
		TLSHandshakeTimeout: timeout, MaxIdleConnsPerHost: 8, ForceAttemptHTTP2: false},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
