package engine

import (
	"context"
	"sync"

	"github.com/xtls/xray-core/app/router"
	routed "github.com/xtls/xray-core/app/router/session"
	"github.com/xtls/xray-core/app/routing"
	"github.com/xtls/xray-core/common/buf"
	xlog "github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/pipe"
	"github.com/xtls/xray-core/common/session"
)

// ownWay lets every UDP packet that comes in over the card leave by the outbound the rules give for its own destination.
//
// The core asks the rules only about the first packet from an address and port. What the port sends later goes the same way,
// until it has been quiet for five to ten minutes: also what the next program sends that gets this port, and all of a call
// that talks to the house and to the world from one port. Here such a flow has a branch for each outbound.
type ownWay struct {
	routing.Dispatcher
	router *router.Router
}

// branch is what the packets of one branch have in common: the outbound. A branch for each destination would not do. Each of
// them would see another port, while calls and games find each other by the one they were told. And VLESS and VMess know a
// flow only by where it comes from: two at once push each other out.
//
// Only for the ports of name servers and of QUIC it is the destination. The core's own answers to lookups do not say whom they
// are from. And rules may go by the name of a site, which the first packet of QUIC tells for its own destination alone.
type branch struct {
	tag  string
	only xnet.Destination
}

func (d ownWay) branch(ctx context.Context, to xnet.Destination) branch {
	if to.Port == 53 || to.Port == 443 {
		return branch{only: to}
	}
	r, err := d.router.PickRoute(&routed.Context{Inbound: session.InboundFromContext(ctx), Outbound: &session.Outbound{Target: to}})
	if err != nil {
		return branch{} // no rule: the core takes the first outbound
	}
	return branch{tag: r.GetOutboundTag()}
}

// DispatchLink gets a whole flow of the card. When it returns the core forgets the flow, and the next packet opens a new one.
func (d ownWay) DispatchLink(ctx context.Context, first xnet.Destination, flow *buf.Link) error {
	if first.Network != xnet.Network_UDP {
		return d.Dispatcher.DispatchLink(ctx, first, flow)
	}
	ctx, end := context.WithCancel(ctx)
	defer end()
	var mu sync.Mutex
	open := map[branch]*pipe.Writer{}
	run := func(b branch, to xnet.Destination, r *pipe.Reader) {
		ctx := session.SubContextFromMuxInbound(ctx) // the core writes into both of these, so each branch has its own
		ctx = xlog.ContextWithAccessMessage(ctx, &xlog.AccessMessage{From: session.InboundFromContext(ctx).Source, To: to, Status: xlog.AccessAccepted})
		if b.only != to { // no names: the first one would decide for the other destinations as well
			session.ContentFromContext(ctx).SniffingRequest.Enabled = false
		}
		d.Dispatcher.DispatchLink(ctx, to, &buf.Link{Reader: r, Writer: answers{flow.Writer, to}})
		r.Interrupt() // or what the outbound left reading waits for ever
		mu.Lock()
		defer mu.Unlock()
		if delete(open, b); len(open) == 0 {
			end()
		}
	}
	go func() {
		defer end()
		for {
			mb, err := flow.Reader.ReadMultiBuffer()
			if err != nil {
				return
			}
			for _, p := range mb {
				to := first
				if p.UDP != nil {
					to = *p.UDP
				}
				b := d.branch(ctx, to)
				mu.Lock()
				w := open[b]
				if w == nil {
					var r *pipe.Reader
					r, w = pipe.New(pipe.WithSizeLimit(1<<20), pipe.DiscardOverflow()) // about as much as the core lets a flow wait
					open[b] = w
					go run(b, to, r)
				}
				mu.Unlock()
				w.WriteMultiBuffer(buf.MultiBuffer{p})
			}
		}
	}()
	<-ctx.Done()
	return nil
}

// answers says whom an answer is from where the outbound does not. An outbound that is done also closes what it writes to, if
// that can be closed. This cannot: the other branches still need the flow.
type answers struct {
	buf.Writer
	from xnet.Destination
}

func (a answers) WriteMultiBuffer(mb buf.MultiBuffer) error {
	for _, p := range mb {
		if p.UDP == nil {
			p.UDP = &a.from
		}
	}
	return a.Writer.WriteMultiBuffer(mb)
}
