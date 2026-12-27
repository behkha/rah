package engine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

type edgeResult struct {
	addr string
	ms   float64
	lost int
}

// scanEdges measures how well each address answers on the plain line: three short connects, one of them with a TLS
// hello when the port carries TLS. It calls each once per finished address and returns the good ones, best first.
func scanEdges(ctx context.Context, line Line, addrs []string, port int, secure bool, workers int, each func(done, good int)) []edgeResult {
	jobs := make(chan string)
	var mu sync.Mutex
	var good []edgeResult
	done := 0
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range jobs {
				r, ok := pingEdge(ctx, line, a, port, secure)
				mu.Lock()
				done++
				if ok {
					good = append(good, r)
				}
				if each != nil {
					each(done, len(good))
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, a := range addrs {
		select {
		case jobs <- a:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	slices.SortFunc(good, func(a, b edgeResult) int {
		if a.lost != b.lost {
			return a.lost - b.lost
		}
		return int(a.ms*10) - int(b.ms*10)
	})
	return good
}

func pingEdge(ctx context.Context, line Line, addr string, port int, secure bool) (edgeResult, bool) {
	r := edgeResult{addr: addr}
	var times []float64
	for i := range 3 {
		if ctx.Err() != nil {
			return r, false
		}
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		t0 := time.Now()
		c, err := line.Dial(cctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
		if err == nil {
			times = append(times, float64(time.Since(t0).Microseconds())/1000)
			if i == 0 && secure {
				t := tls.Client(c, &tls.Config{ServerName: "www.cloudflare.com", InsecureSkipVerify: true})
				err = t.HandshakeContext(cctx)
			}
			c.Close()
		}
		cancel()
		if err != nil {
			if i == 0 {
				return r, false // most addresses that fail once keep failing; do not spend six seconds on them
			}
			r.lost++
		}
	}
	r.ms = median(times)
	return r, r.lost < 2
}

// plainWay opens connections on the physical line, with the TLS hello split so that a name filter does not see it.
func plainWay(line Line) (*Tunnel, error) {
	inst, err := startCore(obj{"log": obj{"loglevel": "none"}, "outbounds": []obj{{"tag": "out", "protocol": "freedom",
		"streamSettings": obj{"sockopt": obj{"interface": line.Iface},
			"finalmask": obj{"tcp": []obj{{"type": "fragment", "settings": Setup{Hello: HelloSplit}.fragment()}}}}}}}, nil, nil)
	if err != nil {
		return nil, err
	}
	return &Tunnel{inst: inst}, nil
}

// resolvers answer DNS over HTTPS at Cloudflare addresses that are not the well-known, blocked ones.
var resolvers = []string{"104.16.249.249", "104.16.248.249", "1.1.1.1"}

// lookup finds a name's IPv4 addresses without trusting the local DNS, which answers blocked names with a wrong address.
func lookup(ctx context.Context, plain dialFunc, name string) []string {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, r := range resolvers {
		c := httpClient(func(ctx context.Context, network, _ string) (net.Conn, error) { return plain(ctx, network, r+":443") }, true, 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", "https://cloudflare-dns.com/dns-query?type=A&name="+url.QueryEscape(name), nil)
		req.Header.Set("Accept", "application/dns-json")
		res, err := c.Do(req)
		if err != nil {
			continue
		}
		var a struct {
			Status int
			Answer []struct {
				Type int
				Data string
			}
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&a)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			continue
		}
		var out []string
		for _, x := range a.Answer {
			if x.Type == 1 {
				out = append(out, x.Data)
			}
		}
		return out
	}
	var r net.Resolver
	out, _ := r.LookupHost(ctx, name)
	return slices.DeleteFunc(out, func(s string) bool { return !isIP(s) })
}

// siteState asks Cloudflare what it says about a domain: "" when all is well, "blocked" when Cloudflare itself has shut
// the domain, "down" when the server behind it does not answer.
func siteState(ctx context.Context, plain dialFunc, edge, domain string) string {
	c := httpClient(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return plain(ctx, network, edge+":443")
	}, true, 8*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+domain+"/", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", browserUA)
	res, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode >= 520 && res.StatusCode <= 526 {
		return "down"
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode == 403 && containsFold(string(body), "Website Access Blocked") {
		return "blocked"
	}
	return ""
}
