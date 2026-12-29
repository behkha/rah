package engine

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	xlog "github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
	confserial "github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all" // every protocol and transport the links can name
	"github.com/xtls/xray-core/proxy/trojan"
	vless "github.com/xtls/xray-core/proxy/vless/outbound"
	xtls "github.com/xtls/xray-core/transport/internet/tls"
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

// open says whether the route has no encryption of its own below the proxy protocol. The core refuses such configs for
// VLESS and Trojan when they lead to a public address. These are the owner's own, so they are built with a local address
// first, and direct puts the real one in afterwards.
func (r Route) open() bool {
	return r.Link.Security == "none" && (r.Link.Protocol == "vless" || r.Link.Protocol == "trojan")
}

func (r Route) direct(list []*core.OutboundHandlerConfig, tag string) error {
	if !r.open() {
		return nil
	}
	to := xnet.NewIPOrDomain(xnet.ParseAddress(r.addr()))
	for _, o := range list {
		if o.Tag != tag {
			continue
		}
		m, err := o.ProxySettings.GetInstance()
		if err != nil {
			return err
		}
		switch c := m.(type) {
		case *vless.Config:
			c.Vnext.Address = to
			o.ProxySettings = serial.ToTypedMessage(c)
		case *trojan.ClientConfig:
			c.Server.Address = to
			o.ProxySettings = serial.ToTypedMessage(c)
		default:
			return fmt.Errorf("the core changed how it describes %s", r.Link.Protocol)
		}
	}
	return nil
}

// startCore runs the core with a JSON-shaped config. routes are those of its outbounds that lead to a server, by tag, apps the apps its
// rules speak of.
func startCore(cfg obj, routes map[string]*Route, apps *owners) (inst *core.Instance, err error) {
	defer caught(&err)
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	pb, err := confserial.LoadJSONConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the core refused the config: %w", err)
	}
	for tag, r := range routes {
		if err := r.direct(pb.Outbound, tag); err != nil {
			return nil, err
		}
	}
	in := pb.Inbound
	pb.Inbound = nil
	inst, err = core.New(pb)
	if err != nil {
		return nil, fmt.Errorf("the core did not start: %w", err)
	}
	inst.Dispatcher = ownWay{inst.Dispatcher, inst.Router, apps} // before the inbounds, which hand their connections to it
	for i := 0; i < len(in) && err == nil; i++ {
		err = core.AddInboundHandler(inst, in[i])
	}
	if err == nil {
		err = inst.Start()
	}
	if err != nil {
		inst.Close()
		return nil, fmt.Errorf("the core did not start: %w", err)
	}
	return inst, nil
}

// OpenTunnel starts a core that sends everything through one route, bound to iface.
func OpenTunnel(r Route, iface string) (*Tunnel, error) {
	inst, err := startCore(obj{"log": obj{"loglevel": "none"}, "outbounds": []obj{r.outbound("proxy", iface)}}, map[string]*Route{"proxy": &r}, nil)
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

// browser is a client that greets sites the way Chrome does. Everything that judges a route asks with it: some lines read
// along in a config without encryption, let other programs through and drop this greeting, so that no page opens in Chrome.
func browser(dial dialFunc, fresh bool, timeout time.Duration) *http.Client {
	c := httpClient(dial, fresh, timeout)
	c.Transport.(*http.Transport).DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		host, _, _ := net.SplitHostPort(addr)
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		site := xtls.UClient(raw, &tls.Config{ServerName: host}, xtls.GetFingerprint("chrome")).(*xtls.UConn)
		if err := site.WebsocketHandshakeContext(ctx); err != nil { // Chrome's greeting for HTTP/1.1, all this client speaks
			raw.Close()
			return nil, err
		}
		return site, nil
	}
	return c
}
