package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// NameServer is one server the running connection asks for names.
type NameServer struct {
	Addr   string `json:"addr"`   // an IPv4 address or an https:// address
	Direct bool   `json:"direct"` // reached on the plain line instead of through the tunnel
}

// Public name servers are always asked through the tunnel: on Iranian lines something else answers in their place.
var publicDNS = map[string]string{"1.1.1.1": "Cloudflare", "1.0.0.1": "Cloudflare", "8.8.8.8": "Google", "8.8.4.4": "Google", "9.9.9.9": "Quad9",
	"149.112.112.112": "Quad9", "208.67.222.222": "OpenDNS", "208.67.220.220": "OpenDNS", "94.140.14.14": "AdGuard", "94.140.15.15": "AdGuard"}

// SystemDNS is the choice that keeps the computer's own name servers.
const SystemDNS = "system"

// parseDNS reads what the person typed: one or more addresses.
func parseDNS(text string) (out []string, err error) {
	for _, s := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' }) {
		if a, e := netip.ParseAddr(s); e == nil && a.Is4() && !a.IsLoopback() && !a.IsUnspecified() {
			out = append(out, s)
		} else if u, e := url.Parse(s); e == nil && u.Scheme == "https" && u.Host != "" {
			out = append(out, s)
		} else {
			return nil, fmt.Errorf("%s is not a DNS address", s)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("type a DNS address")
	}
	return out[:min(3, len(out))], nil
}

// nameServers turns the person's choice into servers and how to reach each on this line. Empty means automatic.
func nameServers(ctx context.Context, choice string, line Line) (out []NameServer) {
	var addrs []string
	switch choice {
	case "":
		return nil
	case SystemDNS:
		addrs = ownNameServers(line)
	default:
		addrs, _ = parseDNS(choice)
	}
	for _, a := range addrs {
		s := NameServer{Addr: a}
		if choice == SystemDNS && publicDNS[a] == "" {
			s.Direct = true
		} else if isIP(a) && publicDNS[a] == "" {
			_, err := reallyDirect(ctx, line, a)
			s.Direct = err == nil
		}
		out = append(out, s)
	}
	return out
}

func question(name string) *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), dns.TypeA)
	return q
}

// askDirect asks one server on the plain line for a name and returns the addresses it gives.
func askDirect(ctx context.Context, line Line, server, name string) (addrs []string, took time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	c, err := line.Dial(ctx, "udp", server+":53")
	if err != nil {
		return nil, 0, err
	}
	defer c.Close()
	d, _ := ctx.Deadline()
	c.SetDeadline(d)
	co := &dns.Conn{Conn: c}
	if err := co.WriteMsg(question(name)); err != nil {
		return nil, 0, err
	}
	a, err := co.ReadMsg()
	if err != nil {
		return nil, 0, err
	}
	for _, r := range a.Answer {
		if x, ok := r.(*dns.A); ok {
			addrs = append(addrs, x.A.String())
		}
	}
	if len(addrs) == 0 {
		return nil, 0, errors.New("empty answer")
	}
	slices.Sort(addrs)
	return addrs, time.Since(t0), nil
}

var errReplaced = errors.New("this line answers in its place")

// reallyDirect says whether a server itself can be asked on the plain line. Many Iranian lines answer every DNS question
// themselves, whoever it was sent to. An address that cannot exist shows it: if that one gives the same answer, the
// answer did not come from the server.
func reallyDirect(ctx context.Context, line Line, server string) (time.Duration, error) {
	const name, nobody = "www.google.com", "192.0.2.53"
	type reply struct {
		addrs []string
		err   error
	}
	fake := make(chan reply, 1)
	go func() {
		a, _, err := askDirect(ctx, line, nobody, name)
		fake <- reply{a, err}
	}()
	addrs, took, err := askDirect(ctx, line, server, name)
	f := <-fake
	if err != nil {
		return 0, err
	}
	if f.err == nil && slices.Equal(f.addrs, addrs) {
		return 0, errReplaced
	}
	return took, nil
}

// tryDNS checks a choice before it is saved and says how quickly it answers.
func (a *App) tryDNS(ctx context.Context, choice string) (string, error) {
	if choice == "" {
		return "", nil
	}
	if choice != SystemDNS {
		if _, err := parseDNS(choice); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	line, now, plain, reach := a.line, a.now, a.plain, a.reach
	a.mu.Unlock()
	if reach != ReachWorld {
		return "", nil // no way to tell now
	}
	list := nameServers(ctx, choice, line)
	if len(list) == 0 {
		return "", errors.New("this computer has no DNS address of its own")
	}
	s := list[0]
	if s.Direct {
		_, d, err := askDirect(ctx, line, s.Addr, "www.google.com")
		if err != nil {
			return "", fmt.Errorf("no answer from %s", s.Addr)
		}
		return fmt.Sprintf("Answers in %d ms.", d.Milliseconds()), nil
	}
	// Through a route of its own, the way the running connection would ask.
	dial := plain.Dial
	if now != nil {
		if r, ok := a.route(ctx, *now); ok {
			if t, err := OpenTunnel(r, line.Iface); err == nil {
				defer t.Close()
				dial = t.Dial
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if isIP(s.Addr) {
		t0 := time.Now()
		c, err := dial(ctx, "tcp", s.Addr+":53")
		if err != nil {
			return "", fmt.Errorf("no answer from %s", s.Addr)
		}
		defer c.Close()
		// The core's own connections ignore deadlines; closing is what ends a wait.
		defer context.AfterFunc(ctx, func() { c.Close() })()
		co := &dns.Conn{Conn: c}
		if co.WriteMsg(question("www.google.com")) != nil {
			return "", fmt.Errorf("no answer from %s", s.Addr)
		}
		if _, err := co.ReadMsg(); err != nil {
			return "", fmt.Errorf("no answer from %s", s.Addr)
		}
		return fmt.Sprintf("Answers in %d ms.", time.Since(t0).Milliseconds()), nil
	}
	t0 := time.Now()
	if err := askHTTPS(ctx, dial, s.Addr); err != nil {
		return "", fmt.Errorf("no answer from %s", s.Addr)
	}
	return fmt.Sprintf("Answers in %d ms.", time.Since(t0).Milliseconds()), nil
}

func sameServers(a, b []NameServer) bool { return slices.Equal(a, b) }
