package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
)

// The rules for apps. The core has such rules too, but it looks through all programs again for every rule and, because of branch,
// for every UDP packet. And it knows neither which app a helper program belongs to nor whom Safari's connections are for. So the
// app behind a flow is looked for here, once, and the flow gets a user whose name tells the core's rules where that app goes.

// appUser stands before a way in the name of such a user.
const appUser = "app goes "

// owners knows the ways of the apps that have a rule.
type owners struct {
	ways map[string]string // by name in small letters

	// Who had a UDP port a moment ago. What is refused ends its flow, and an app that keeps trying begins one with every packet.
	mu   sync.Mutex
	last map[xnet.Destination]sighting
}

type sighting struct {
	way string
	at  time.Time
}

// newOwners is nil when no rule is about an app. Then nobody has to be looked for.
func newOwners(rules []Rule) *owners {
	o := &owners{ways: map[string]string{}, last: map[xnet.Destination]sighting{}}
	for _, r := range rules {
		if r.Kind == RuleApp {
			o.ways[strings.ToLower(r.Name)] = r.Way
		}
	}
	if len(o.ways) == 0 {
		return nil
	}
	return o
}

// way says where the app goes that a flow is from, "" when no rule is about it or when it is not to be found.
func (o *owners) way(from, to xnet.Destination) string {
	if !from.IsValid() || !from.Address.Family().IsIP() {
		return ""
	}
	if to.Network != xnet.Network_UDP {
		return o.find("tcp", from, to)
	}
	o.mu.Lock()
	s, known := o.last[from]
	o.mu.Unlock()
	if !known || time.Since(s.at) > quietPort {
		s.way = o.find("udp", from, to)
	}
	s.at = time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.last) > 1000 {
		clear(o.last)
	}
	o.last[from] = s
	return s.way
}

func (o *owners) find(network string, from, to xnet.Destination) string {
	there, port := "", xnet.Port(0)
	if to.Address.Family().IsIP() && !from.Address.IP().IsLoopback() { // from there the connection is one to the local port
		there, port = to.Address.IP().String(), to.Port
	}
	t0 := time.Now()
	pid, _, path, err := xnet.FindProcess(network, from.Address.IP().String(), uint16(from.Port), there, uint16(port))
	heard.owner(time.Since(t0), err == nil)
	if err != nil {
		return ""
	}
	if way := o.of(path); way != "" {
		return way
	}
	return o.of(behind(pid, path))
}

// of is the way of the program at path: of the app it lies in, the outermost where one lies in another, or of its own file.
func (o *owners) of(path string) string {
	parts := strings.Split(strings.ToLower(path), "/")
	app, file := "", parts[len(parts)-1]
	if i := slices.IndexFunc(parts, func(p string) bool { return strings.HasSuffix(p, ".app") }); i >= 0 {
		app = parts[i]
	}
	return first(o.ways[app], o.ways[strings.TrimSuffix(app, ".app")], o.ways[file]) // the second for a name that was typed in
}

// signed gives a flow the user by whom the rules know its app.
func (d ownWay) signed(ctx context.Context, to xnet.Destination) context.Context {
	in := session.InboundFromContext(ctx)
	if d.apps == nil || in == nil || in.Tag == ownTag || to.Port == 53 { // lookups are the system's, whoever wants to know
		return ctx
	}
	own := *in // the branches of a flow share the other one
	own.User = &protocol.MemoryUser{}
	if way := d.apps.way(in.Source, to); way != "" {
		own.User.Email = appUser + way
	}
	return session.ContextWithInbound(ctx, &own)
}

// signature is the name of that user, "" when no rule is about the app.
func signature(ctx context.Context) string {
	if in := session.InboundFromContext(ctx); in != nil && in.User != nil {
		return in.User.Email
	}
	return ""
}
