package engine

import (
	"math/rand/v2"
	"net/netip"
	"strings"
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

// knownEdges are Cloudflare addresses from different ranges, so no name lookup is needed (the local DNS may lie).
var knownEdges = []string{"172.67.97.203", "104.17.38.244", "104.19.57.102", "162.159.140.10", "141.101.113.10"}

// siteEdges are the Cloudflare addresses of well-known sites, renewed with build/edges.py. Where a line is cut off from the world, the
// filter still lets some addresses through, and three times as many of these as of others: 10 of 139, and 12 of 500 drawn at random.
var siteEdges = strings.Fields("104.16.0.34 104.16.1.34 104.16.2.34 104.16.2.189 104.16.3.34 104.16.3.189 104.16.4.34 104.16.4.189 104.16.5.34 104.16.5.189 " +
	"104.16.6.34 104.16.6.189 104.16.7.34 104.16.8.34 104.16.9.34 104.16.10.34 104.16.11.34 104.16.14.28 104.16.15.28 104.16.24.14 " +
	"104.16.25.14 104.16.56.10 104.16.57.10 104.16.62.16 104.16.63.16 104.16.79.73 104.16.80.73 104.16.97.215 104.16.98.215 " +
	"104.16.99.215 104.16.100.215 104.16.101.215 104.16.102.112 104.16.103.112 104.16.123.96 104.16.124.96 104.16.132.229 " +
	"104.16.133.229 104.16.137.209 104.16.138.209 104.16.139.209 104.16.140.209 104.16.141.209 104.16.142.237 104.16.143.237 " +
	"104.16.212.131 104.16.213.131 104.17.24.14 104.17.25.14 104.17.29.3 104.17.30.3 104.17.38.96 104.17.39.96 104.17.110.184 " +
	"104.17.110.190 104.17.111.184 104.17.111.190 104.17.134.117 104.17.135.117 104.17.140.186 104.17.141.186 104.17.147.22 " +
	"104.17.148.22 104.17.172.30 104.17.173.30 104.17.241.235 104.17.242.235 104.18.0.22 104.18.1.22 104.18.2.81 104.18.3.81 " +
	"104.18.4.118 104.18.5.118 104.18.6.201 104.18.7.201 104.18.8.70 104.18.8.208 104.18.9.70 104.18.9.208 104.18.10.81 104.18.10.207 " +
	"104.18.11.81 104.18.11.207 104.18.12.149 104.18.12.179 104.18.13.149 104.18.13.179 104.18.20.57 104.18.20.94 104.18.21.57 " +
	"104.18.21.94 104.18.22.19 104.18.23.19 104.18.26.47 104.18.26.48 104.18.27.47 104.18.27.48 104.18.30.170 104.18.31.170 " +
	"104.18.32.47 104.18.32.151 104.18.32.205 104.18.32.250 104.18.33.45 104.18.33.217 104.18.34.51 104.18.34.238 104.18.35.15 " +
	"104.18.36.195 104.18.37.101 104.18.39.114 104.18.39.123 104.18.39.196 104.18.40.68 104.18.40.99 104.18.40.121 104.18.41.9 " +
	"104.18.41.61 104.18.41.158 104.18.41.241 104.18.42.54 104.18.42.79 104.18.43.76 104.18.43.94 104.18.43.174 104.18.43.178 " +
	"104.18.43.187 104.18.86.42 104.18.87.42 104.18.94.41 104.18.95.41 104.18.97.112 104.18.98.112 104.18.113.47 104.18.114.47 " +
	"104.18.128.226 104.18.129.226 104.18.178.120 104.18.179.120 104.18.213.225 104.18.214.225 104.18.222.226 104.18.223.226 " +
	"104.19.173.68 104.19.174.68 104.19.250.10 104.19.251.10 104.20.10.66 104.20.11.66 104.20.33.175 104.20.37.229 104.20.41.132 " +
	"104.26.2.143 104.26.3.143 104.26.4.138 104.26.5.138 104.26.12.65 104.26.13.65 162.159.128.232 162.159.128.233 162.159.129.67 " +
	"162.159.129.87 162.159.129.232 162.159.130.67 162.159.130.86 162.159.130.87 162.159.130.232 162.159.130.234 162.159.133.86 " +
	"162.159.133.232 162.159.133.234 162.159.134.232 162.159.134.234 162.159.135.232 162.159.135.234 162.159.136.232 162.159.136.234 " +
	"162.159.137.232 162.159.138.232 162.159.140.4 162.159.152.4 162.159.152.17 162.159.153.4 162.159.153.247 172.64.144.69 " +
	"172.64.144.78 172.64.144.82 172.64.144.162 172.64.144.180 172.64.145.177 172.64.145.202 172.64.146.15 172.64.146.98 172.64.146.195 " +
	"172.64.146.247 172.64.147.135 172.64.147.157 172.64.147.188 172.64.148.60 172.64.148.133 172.64.148.142 172.64.150.155 " +
	"172.64.151.61 172.64.152.241 172.64.153.18 172.64.153.205 172.64.154.39 172.64.154.211 172.64.155.6 172.64.155.51 172.64.155.105 " +
	"172.64.155.209 172.66.0.4 172.66.135.29 172.66.137.42 172.66.149.96 172.66.172.219 172.66.175.83 172.67.68.11 172.67.68.87 " +
	"172.67.70.226")

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// clientName is how the app introduces itself to the speed test files. Some refuse browsers and Go's default name.
const clientName = "rah/1.0"

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
