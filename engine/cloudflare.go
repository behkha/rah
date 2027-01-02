package engine

import (
	"context"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	cfHTTPSPorts = map[int]bool{443: true, 2053: true, 2083: true, 2087: true, 2096: true, 8443: true}
	cfHTTPPorts  = map[int]bool{80: true, 8080: true, 8880: true, 2052: true, 2082: true, 2086: true, 2095: true}
)

// cfRanges are Cloudflare's own addresses. Others that answer on 443 (customers' own ranges) cannot carry our zone.
var cfRanges = prefixes("173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 " +
	"190.93.240.0/20 188.114.96.0/20 197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 " +
	"172.64.0.0/13 131.0.72.0/22")

// scanRanges are the parts that serve websites. Left out on purpose: 108.162.192.0/20, 162.159.0.0/18, 172.64.32.0/19, 172.65.0.0/16,
// 173.245.58.0/23 and 198.41.192.0/19. They answer a greeting, often sooner than the others, and then carry no page: 0 of 62 addresses
// there did, on two operators, and 254 of 258 in these ranges.
var scanRanges = prefixes("104.16.0.0/13 104.24.0.0/14 172.64.64.0/18 172.64.128.0/17 172.66.0.0/15 162.159.128.0/17 188.114.96.0/22 " +
	"141.101.112.0/20 190.93.240.0/20 173.245.48.0/21")

func prefixes(s string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range strings.Fields(s) {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

func isCloudflare(addr string) bool { return within(cfRanges, addr) }

// opensPages says whether an address belongs to the parts that serve websites.
func opensPages(addr string) bool { return within(scanRanges, addr) }

func within(ranges []netip.Prefix, addr string) bool {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	for _, p := range ranges {
		if p.Contains(a.Unmap()) {
			return true
		}
	}
	return false
}

// randomEdges draws n Cloudflare addresses, at most one from each /24 (all of a /24 takes the same route).
func randomEdges(n int) []string {
	total := 0
	for _, p := range scanRanges {
		total += 1 << (24 - p.Bits())
	}
	seen, out := map[[3]byte]bool{}, make([]string, 0, n)
	for tries := 0; len(out) < n && tries < n*20; tries++ {
		i := rand.IntN(total)
		for _, p := range scanRanges {
			size := 1 << (24 - p.Bits())
			if i >= size {
				i -= size
				continue
			}
			b := p.Addr().As4()
			v := int(b[0])<<16 | int(b[1])<<8 | int(b[2]) + i
			k := [3]byte{byte(v >> 16), byte(v >> 8), byte(v)}
			if !seen[k] {
				seen[k] = true
				out = append(out, netip.AddrFrom4([4]byte{k[0], k[1], k[2], byte(1 + rand.IntN(254))}).String())
			}
			break
		}
	}
	return out
}

// On the day everything abroad was shut (2 January 2027), three Cloudflare addresses in a hundred stayed open, each for itself and not
// whole ranges, and configs ran at full speed through them. Nobody knows such a list by heart, so it takes many knocks to find some.
var opened struct {
	sync.Mutex
	edges []string  // found so the last time
	when  time.Time // that was
	all   bool      // it went on to the end, and there is no more to find at the moment
}

// openEdges are the addresses the last look around has found open.
func openEdges() []string {
	opened.Lock()
	defer opened.Unlock()
	return slices.Clone(opened.edges)
}

// lookAround knocks on hundreds of Cloudflare addresses, one in each /24, until enough take a connection. Once it has been through all of
// them it rests for a minute: a line that is cut off is looked at every few seconds.
func lookAround(ctx context.Context, line Line, enough int) []string {
	opened.Lock()
	fresh := time.Since(opened.when) < time.Minute
	if fresh && (opened.all || len(opened.edges) >= enough) {
		defer opened.Unlock()
		return slices.Clone(opened.edges)
	}
	var out []string
	if fresh {
		out = slices.Clone(opened.edges)
	}
	opened.when, opened.all = time.Now(), true // nobody else need begin meanwhile
	opened.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	pace := time.NewTicker(3 * time.Millisecond) // a home router loses connections when they come all at once
	defer pace.Stop()
knocking:
	for _, a := range randomEdges(900) {
		select {
		case <-pace.C:
		case <-ctx.Done():
			break knocking
		}
		wg.Go(func() {
			ctx, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer stop()
			c, err := line.Dial(ctx, "tcp", a+":443")
			if err != nil {
				return
			}
			c.Close()
			mu.Lock()
			defer mu.Unlock()
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
			if len(out) >= enough {
				cancel()
			}
		})
	}
	wg.Wait()
	opened.Lock()
	defer opened.Unlock()
	if opened.all = ctx.Err() == nil; len(out) > 0 {
		opened.edges = out
	}
	return slices.Clone(opened.edges)
}

// knownEdges are Cloudflare addresses from different ranges, so no name lookup is needed (the local DNS may lie).
var knownEdges = []string{"172.67.97.203", "104.17.38.244", "104.19.57.102", "162.159.140.10", "141.101.113.10"}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// clientName is how the app introduces itself to the speed test files. Some refuse browsers and Go's default name.
const clientName = "rah/1.0"

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
