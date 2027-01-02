//go:build lab

package engine

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"hash/fnv"
	"io"
	"math/big"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Made-up lines to try a search on: tunnels that lead to a server inside this program, over ways whose length, width and faults are
// known. So it is known, too, which config is the best one there.

// gate is a place everything has to pass at a certain rate.
type gate struct {
	mu   sync.Mutex
	rate float64 // Mbit/s, 0 for any
	next time.Time
}

// pass waits until the bytes are through.
func (g *gate) pass(bytes int) {
	g.mu.Lock()
	if g.rate == 0 {
		g.mu.Unlock()
		return
	}
	if now := time.Now(); g.next.Before(now) {
		g.next = now
	}
	g.next = g.next.Add(time.Duration(float64(bytes) * 8 / g.rate * 1e3))
	until := g.next
	g.mu.Unlock()
	time.Sleep(time.Until(until))
}

// way is what a config, or an address, is like on a made-up line.
type way struct {
	trips    int                   // there and back, before a new connection carries something
	warm     int                   // connections it keeps: 0 makes a new one each time, like WebSocket
	rtt      time.Duration         // on top of the line's own
	down, up float64               // Mbit/s at most, 0 for no limit
	loss     float64               // share of connections that never answer
	greets   bool                  // an address that answers a greeting and then refuses every site
	lets     func(Setup, int) bool // which settings get through, all when nil
	choke    func(Setup) float64   // Mbit/s down with a setting, 0 for no limit
}

type madeUp struct {
	name     string
	rtt      time.Duration
	down, up float64
	fade     bool           // the line falls to a fifth for three seconds out of nine
	shut     bool           // it is searched the second way, see open.go
	cut      bool           // cut off from the world
	ways     map[string]way // by config name
	edge     func(addr string) way
	list     []*Config
	lineDown *gate
	lineUp   *gate
	server   *inside
}

func (w *madeUp) edgeWay(r Route) way {
	if !r.Front || w.edge == nil {
		return way{}
	}
	return w.edge(r.addr())
}

// truth is what a route is really worth here.
func (w *madeUp) truth(r Route) Measure {
	c, e := w.ways[r.Link.Name], w.edgeWay(r)
	if c.lets != nil && !c.lets(r.Setup, r.Link.Port) || e.loss == 1 || c.loss == 1 {
		return Measure{Tries: 1, Fails: 1}
	}
	rtt := (w.rtt + c.rtt + e.rtt).Seconds()
	m := Measure{First: rtt * float64(c.trips+2), Open: rtt * float64(c.trips+2), Down: w.down, Up: w.up, Tries: 100, Fails: int(100 * (c.loss + e.loss))}
	if c.warm > 0 {
		m.Open = rtt * 2
	}
	for _, x := range []float64{c.down, e.down} {
		if x > 0 {
			m.Down = min(m.Down, x)
		}
	}
	if c.choke != nil {
		if x := c.choke(r.Setup); x > 0 {
			m.Down = min(m.Down, x)
		}
	}
	for _, x := range []float64{c.up, e.up} {
		if x > 0 {
			m.Up = min(m.Up, x)
		}
	}
	return m
}

// world is a tunnel on a made-up line.
type worldTunnel struct {
	w        *madeUp
	r        Route
	c, e     way
	down, up *gate
	mu       sync.Mutex
	open     int
	gone     context.Context
	end      context.CancelFunc
}

func (w *madeUp) tunnel(r Route) *worldTunnel {
	t := &worldTunnel{w: w, r: r, c: w.ways[r.Link.Name], e: w.edgeWay(r)}
	m := w.truth(r)
	t.down, t.up = &gate{rate: m.Down}, &gate{rate: m.Up}
	// Which way a tunnel's connections take is luck: some get only a part of what others do.
	if luck := rand.Float64(); luck < 0.15 {
		t.down.rate *= 0.4
	}
	t.gone, t.end = context.WithCancel(context.Background())
	return t
}

func (t *worldTunnel) Close() { t.end() }

func (t *worldTunnel) Dial(ctx context.Context, _, addr string) (net.Conn, error) {
	if t.w.truth(t.r).Fails == 1 && t.w.truth(t.r).Tries == 1 || rand.Float64() < t.c.loss+t.e.loss {
		here, there := net.Pipe() // nobody answers
		go io.Copy(io.Discard, there)
		context.AfterFunc(t.gone, func() { there.Close() })
		return here, nil
	}
	trips := t.c.trips
	t.mu.Lock()
	if t.open++; t.c.warm > 0 && t.open > t.c.warm {
		trips = 0
	}
	t.mu.Unlock()
	rtt := t.w.rtt + t.c.rtt + t.e.rtt
	ready := time.Now().Add(time.Duration(trips) * rtt)
	here, a := net.Pipe()
	b, there := net.Pipe()
	type parcel struct {
		at   time.Time
		data []byte
	}
	// Every place on the way holds a few parcels, so that a sender is held back when one of them is full.
	through := func(in chan parcel, room int, do func(*parcel)) chan parcel {
		out := make(chan parcel, room)
		go func() {
			defer close(out)
			for p := range in {
				do(&p)
				select {
				case out <- p:
				case <-t.gone.Done():
					return
				}
			}
		}()
		return out
	}
	pump := func(from, to net.Conn, after time.Time, own, line *gate) {
		read := make(chan parcel)
		var first time.Time
		sent := 0
		way := through(read, 1, func(p *parcel) {
			time.Sleep(time.Until(after))
			if first.IsZero() {
				first = time.Now()
			}
			// A connection starts slowly: 14 KB in the first trip, twice as much in each that follows.
			for round, room := 0, 14_000; round < 10; round, room = round+1, room+14_000<<(round+1) {
				if sent < room {
					time.Sleep(time.Until(first.Add(time.Duration(round) * rtt)))
					break
				}
			}
			sent += len(p.data)
			own.pass(len(p.data))
		})
		way = through(way, 512, func(p *parcel) { line.pass(len(p.data)); p.at = time.Now().Add(rtt / 2) })
		go func() {
			defer to.Close()
			for p := range way {
				time.Sleep(time.Until(p.at))
				if _, err := to.Write(p.data); err != nil {
					break
				}
			}
			from.Close()
			for range way {
			}
		}()
		defer close(read)
		for {
			buf := make([]byte, 8<<10)
			n, err := from.Read(buf)
			if n > 0 {
				select {
				case read <- parcel{data: buf[:n]}:
				case <-t.gone.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go pump(a, b, ready, t.up, t.w.lineUp)
	go pump(b, a, ready, t.down, t.w.lineDown)
	context.AfterFunc(t.gone, func() { a.Close(); b.Close() })
	t.w.server.take(there)
	return here, nil
}

// inside is the server all made-up lines lead to. It answers for the hosts a search asks.
type inside struct{ conns chan net.Conn }

func (s *inside) take(c net.Conn)           { s.conns <- c }
func (s *inside) Accept() (net.Conn, error) { return <-s.conns, nil }
func (s *inside) Close() error              { return nil }
func (s *inside) Addr() net.Addr            { return &net.TCPAddr{} }

var theInside = sync.OnceValue(func() *inside {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "made up"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"www.gstatic.com", "speed.cloudflare.com", "cachefly.cachefly.net", "dl.google.com", "cdn.kernel.org", "ftp.mozilla.org"}}
	der, _ := x509.CreateCertificate(crand.Reader, cert, cert, &key.PublicKey, key)
	cert, _ = x509.ParseCertificate(der)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	x509.SetFallbackRoots(roots) // with GODEBUG=x509usefallbackroots=1 instead of the system's
	s := &inside{conns: make(chan net.Conn, 64)}
	zeros := make([]byte, 64<<10)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/generate_204":
			w.WriteHeader(204)
		case r.Method == "POST":
			io.Copy(io.Discard, r.Body)
		default:
			var from, to int64
			fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to)
			w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
			w.WriteHeader(206)
			for left := to - from + 1; left > 0; {
				n, err := w.Write(zeros[:min(left, int64(len(zeros)))])
				if left -= int64(n); err != nil {
					return
				}
			}
		}
	})
	srv := &http.Server{Handler: h, TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, NextProtos: []string{"http/1.1"}}}
	go srv.Serve(tls.NewListener(s, srv.TLSConfig))
	return s
})

// ---- the lines ----

func (w *madeUp) add(kind, name string, x way) {
	n := len(w.list) + 1
	id := "11111111-1111-4111-8111-111111111111"
	link := map[string]string{
		"xhttp":   "vless://%s@104.17.38.244:443?type=xhttp&security=tls&sni=a%d.example.com&host=a%d.example.com&path=%%2Fx",
		"grpc":    "vless://%s@104.17.38.244:8443?type=grpc&security=tls&sni=a%d.example.com&host=a%d.example.com&serviceName=g",
		"ws":      "vless://%s@104.17.38.244:2087?type=ws&security=tls&sni=a%d.example.com&host=a%d.example.com&path=%%2Fw",
		"plain":   "vless://%s@104.17.38.244:2086?type=httpupgrade&security=none&sni=a%d.example.com&host=a%d.example.com&path=%%2Fh",
		"dns":     "vless://%s@z%d.example.com:53?type=kcp&security=none&x=%d&fm=FM",
		"reality": "vless://%s@192.0.2.10:443?type=tcp&security=reality&flow=xtls-rprx-vision&pbk=%[1]s&sni=b%[2]d.example.com&fp=chrome&x=%[3]d",
	}[kind]
	link = fmt.Sprintf(link, id, n, n)
	if kind == "reality" {
		link = strings.Replace(link, "192.0.2.10", fmt.Sprintf("198.51.%d.%d", 100+n/250, 1+n%250), 1)
		link = strings.Replace(link, "pbk="+id, "pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", 1)
	}
	link = strings.Replace(link, "FM", url.QueryEscape(fmt.Sprintf(`{"udp":[{"type":"xdns","settings":{"domains":[{"names":["z%d.example.com"]}]}}]}`, n)), 1)
	l, err := ParseLink(link + "#" + name)
	if err != nil {
		panic(err)
	}
	if x.trips == 0 {
		x.trips = map[string]int{"xhttp": 2, "grpc": 2, "ws": 3, "plain": 2, "reality": 2, "dns": 1}[kind]
		x.warm = map[string]int{"xhttp": 3, "grpc": 1}[kind]
	}
	w.ways[name] = x
	w.list = append(w.list, gather([]*Link{l}, nil, nil)...)
}

func hash01(s string) float64 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return float64(h.Sum32()%10007) / 10007
}

func madeUpLines() map[string]func() *madeUp {
	base := func(name string, down, up float64, rtt int) *madeUp {
		w := &madeUp{name: name, down: down, up: up, rtt: time.Duration(rtt) * time.Millisecond, ways: map[string]way{}, server: theInside()}
		w.lineDown, w.lineUp = &gate{rate: down}, &gate{rate: up}
		// Not every address answers, and they are not all as near.
		w.edge = func(a string) way {
			x := hash01(a)
			if x < 0.35 {
				return way{loss: 1}
			} else if x < 0.42 {
				return way{loss: 1, greets: true}
			}
			return way{rtt: time.Duration(40*hash01(a+"rtt")) * time.Millisecond}
		}
		return w
	}
	seven := func(w *madeUp, change func(kind, name string, x *way)) *madeUp {
		for _, k := range []string{"xhttp", "plain", "xhttp", "grpc", "ws", "plain", "plain"} {
			name, x := fmt.Sprintf("%s-%d", k, len(w.list)+1), way{}
			change(k, name, &x)
			w.add(k, name, x)
		}
		dead := way{loss: 1}
		w.add("reality", "dead-8", dead)
		w.add("reality", "dead-9", dead)
		return w
	}
	return map[string]func() *madeUp{
		"even: all alike, a line of 60/30": func() *madeUp { return seven(base("even", 60, 30, 130), func(string, string, *way) {}) },
		"one good: all but one are throttled": func() *madeUp {
			return seven(base("one good", 60, 30, 130), func(_, name string, x *way) {
				if x.down, x.up = 6, 3; name == "ws-5" {
					x.down, x.up = 0, 0
				}
			})
		},
		"uploads choked where there is no TLS": func() *madeUp {
			return seven(base("choked", 40, 20, 130), func(kind, _ string, x *way) {
				if x.up = 0.4; kind == "ws" || kind == "xhttp" {
					x.up = 0
				}
			})
		},
		"uploads choked where there is TLS": func() *madeUp {
			return seven(base("choked", 40, 20, 130), func(kind, _ string, x *way) {
				if x.up = 0.4; kind == "plain" {
					x.up = 0
				}
			})
		},
		"fading: the line breaks down every few seconds": func() *madeUp {
			w := base("fading", 60, 30, 130)
			w.fade = true
			return seven(w, func(kind, _ string, x *way) {
				if kind == "xhttp" || kind == "plain" {
					x.down = 9
				}
			})
		},
		"address: the near ones are throttled": func() *madeUp {
			w := base("address", 60, 30, 130)
			w.edge = func(a string) way {
				if x := hash01(a); x < 0.35 {
					return way{loss: 1}
				} else if x < 0.75 {
					return way{down: 5, up: 3}
				}
				return way{rtt: 25 * time.Millisecond}
			}
			return seven(w, func(string, string, *way) {})
		},
		"door: only Safari's look gets through": func() *madeUp {
			return seven(base("door", 40, 20, 130), func(_, _ string, x *way) {
				x.lets = func(s Setup, _ int) bool { return s.Look == "safari" || s.Name == NameCase && s.Look == "" }
			})
		},
		"setting: the usual one is throttled": func() *madeUp {
			return seven(base("setting", 60, 30, 130), func(_, _ string, x *way) {
				x.choke = func(s Setup) float64 {
					if s.Port == 2053 || s.Pool == 8 {
						return 0
					}
					return 4
				}
			})
		},
		"poor: 3/1 Mbit/s, far, pages get lost": func() *madeUp {
			return seven(base("poor", 3, 1, 500), func(_, _ string, x *way) { x.loss = 0.06 })
		},
		"fast: 300/200, near": func() *madeUp { return seven(base("fast", 300, 200, 50), func(string, string, *way) {}) },
		"shut: nearly every address is silent, open ones are looked for first": func() *madeUp {
			w := base("shut", 40, 15, 130)
			w.shut = true
			w.edge = func(a string) way {
				if share := map[bool]float64{true: 0.03, false: 0.003}[slices.Contains(siteEdges, a)]; slices.Contains(knownEdges, a) || hash01(a+"shut") > share {
					return way{loss: 1}
				}
				return way{rtt: time.Duration(40*hash01(a+"rtt")) * time.Millisecond}
			}
			return seven(w, func(string, string, *way) {})
		},
		"dns beside others: it must not have a turn, though it would be the quickest to answer": func() *madeUp {
			w := seven(base("dns beside others", 60, 30, 200), func(string, string, *way) {})
			w.add("dns", "dns-10", way{rtt: -150 * time.Millisecond, down: 4, up: 0.6})
			return w
		},
		"dns and one that chokes, on a line that is cut off": func() *madeUp {
			w := base("dns and choking", 60, 30, 130)
			w.cut = true
			w.add("reality", "chokes-1", way{loss: 0.7, down: 5, up: 1})
			w.add("reality", "chokes-2", way{loss: 0.85, down: 5, up: 1})
			w.add("reality", "crawls-3", way{rtt: 1100 * time.Millisecond, down: 3, up: 0.3})
			w.add("dns", "dns-4", way{down: 4, up: 0.6})
			return w
		},
		"dns and one that chokes, on any other line": func() *madeUp {
			w := base("dns and choking", 60, 30, 130)
			w.add("reality", "chokes-1", way{loss: 0.85, down: 5, up: 1})
			w.add("dns", "dns-2", way{down: 4, up: 0.6})
			return w
		},
		"dns alone: everything else is shut": func() *madeUp {
			w := seven(base("dns alone", 60, 30, 130), func(string, string, *way) {})
			w.edge = func(string) way { return way{loss: 1} }
			w.add("dns", "dns-10", way{down: 4, up: 0.6})
			return w
		},
		"single: one config": func() *madeUp { w := base("single", 60, 30, 130); w.add("xhttp", "xhttp-1", way{}); return w },
		"list: 120 servers, two thirds dead": func() *madeUp {
			w := base("list", 80, 40, 60)
			for i := range 120 {
				name := fmt.Sprintf("server-%d", i+1)
				x := way{rtt: time.Duration(300*hash01(name+"rtt")) * time.Millisecond, down: 1 + 60*hash01(name+"down")*hash01(name+"more"), up: 1 + 30*hash01(name+"up")}
				if hash01(name+"dead") < 0.66 {
					x = way{loss: 1}
				}
				w.add("reality", name, x)
			}
			return w
		},
	}
}

// LabWorlds searches on made-up lines, all at the same time, and says how good the picks are. only picks some of them by a part of
// the name, times repeats each.
func LabWorlds(only string, times int) {
	var names []string
	all := madeUpLines()
	for n := range all {
		if strings.Contains(n, only) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var mu sync.Mutex
	var wg sync.WaitGroup
	lines := map[string][]string{}
	places := make(chan struct{}, 8) // with more at once they fight for the processor
	for _, name := range names {
		for range times {
			wg.Add(1)
			go func() {
				defer wg.Done()
				places <- struct{}{}
				defer func() { <-places }()
				w := all[name]()
				over := make(chan struct{})
				defer close(over)
				if w.fade {
					go func() {
						for i := 0; ; i++ {
							select {
							case <-over:
								return
							case <-time.After(time.Duration(1500+rand.IntN(3000)) * time.Millisecond):
							}
							for g, full := range map[*gate]float64{w.lineDown: w.down, w.lineUp: w.up} {
								g.mu.Lock()
								if g.rate = full; i%2 == 0 {
									g.rate = full / 5
								}
								g.mu.Unlock()
							}
						}
					}()
				}
				t0 := time.Now()
				first := time.Duration(0)
				picks, dead, err := w.search(func() { first = time.Since(t0) })
				took := time.Since(t0)
				// The best there is: every config with every setting, on a good address.
				best, which := 1e9, ""
				for _, c := range w.list {
					for _, a := range randomEdges(60) {
						for _, d := range append(c.Link.doors(c.Front, false), c.Link.knobs(c.Link.doors(c.Front, false)[0], c.Front, false)...) {
							r := Route{Link: c.Link, Front: c.Front, Addr: a, Setup: d}
							if !c.Front {
								r.Addr = c.Link.Address
							}
							if m := w.truth(r); d.Mux == 0 && m.Score() < best {
								best, which = m.Score(), c.Name
							}
						}
					}
				}
				alive := 0
				for _, c := range w.list {
					if w.ways[c.Name].loss < 1 {
						alive++
					}
				}
				said := fmt.Sprintf("%5.1f s, first page %.1f s", took.Seconds(), first.Seconds())
				if err != nil || len(picks) == 0 {
					said += fmt.Sprintf("   NOTHING FOUND: %v", err)
				} else {
					p := picks[0]
					var c *Config
					for _, x := range w.list {
						if x.Key == p.Config {
							c = x
						}
					}
					m := w.truth(Route{Link: c.Link, Front: c.Front, Addr: p.Addr, Setup: p.Setup})
					said += fmt.Sprintf("   %-10s worth %5.2f, best %-10s %5.2f: %3.0f%% worse   it is %3.0f/%3.0f, said %3.0f/%3.0f   %d of %d found, %d dead   %s", p.Name, m.Score(), which, best, 100*(m.Score()/best-1), m.Down, m.Up, p.M.Down, p.M.Up,
						len(w.list)-len(dead), alive, len(dead), p.Setup.Words())
				}
				if slices.ContainsFunc(picks, func(p Pick) bool { return strings.HasPrefix(p.Name, "dns") }) {
					said += "   DNS IS AMONG THE PICKS"
				}
				mu.Lock()
				lines[name] = append(lines[name], said)
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	for _, n := range names {
		fmt.Println(n)
		for _, l := range lines[n] {
			fmt.Println("   ", l)
		}
	}
}

// search runs a whole search on the line.
func (w *madeUp) search(first func()) ([]Pick, []string, error) {
	s := newSearch(Line{}, nil, w.list, Network{}, nil, false)
	s.open = func(r Route) (tunnel, error) { return w.tunnel(r), nil }
	s.greet = func(ctx context.Context, a string) bool {
		e := w.edge(a)
		if e.loss == 1 && !e.greets {
			pause(ctx, 2*time.Second)
			return false
		}
		pause(ctx, 2*(w.rtt+e.rtt))
		return true
	}
	s.onFirst = func(Route) { first() }
	s.on(w.cut)
	if w.shut {
		s.given = openEdges(context.Background(), s.greet, nil, func(Opened) {})
	}
	picks, dead, err := s.run(context.Background())
	if os.Getenv("SHOW") != "" {
		showing.Lock()
		defer showing.Unlock()
		fmt.Printf("%s, %d picks, %v, most of a small heat got %.1f; %s\n", w.name, len(picks), err, s.cap, s.said())
		s.table(w.truth)
	}
	return picks, dead, err
}

var showing sync.Mutex // one table at a time
