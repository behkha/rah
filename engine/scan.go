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
	"time"
)

// greet says whether an address answers a TLS greeting on the plain line. Nearly all that do carry pages; of those that only take a
// connection many do not. One connection for each address: with three, at many addresses at once, a home router loses most of them.
func greet(ctx context.Context, line Line, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := line.Dial(ctx, "tcp", net.JoinHostPort(addr, "443"))
	if err != nil {
		return false
	}
	defer c.Close()
	return tls.Client(c, &tls.Config{ServerName: "www.cloudflare.com", InsecureSkipVerify: true}).HandshakeContext(ctx) == nil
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
