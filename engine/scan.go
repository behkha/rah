package engine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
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

// lookup finds a name's IPv4 addresses without trusting the local DNS, which answers blocked names with a wrong address. Many lines cut
// resolvers off without a word, so once the local one has given an address that is not the filter's, they get a moment more and no longer.
func lookup(ctx context.Context, plain dialFunc, name string) []string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var near []string
	asked := make(chan struct{})
	go func() {
		defer close(asked)
		list, _ := new(net.Resolver).LookupHost(ctx, name)
		if list = slices.DeleteFunc(list, func(s string) bool { return !isIP(s) }); len(list) > 0 && !filtered(list) {
			near = list
			time.AfterFunc(1200*time.Millisecond, cancel)
		}
	}()
	if out, err := askOver(ctx, plain, name, dns.TypeA); err == nil {
		return out
	}
	<-asked
	return near
}

// askOver asks for one kind of record over HTTPS, so that nobody on the way can answer instead. All resolvers at once: one after the
// other took six seconds on a line that cuts them off.
func askOver(ctx context.Context, dial dialFunc, name string, kind uint16) (out []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	type answer struct {
		list []string
		err  error
	}
	ch := make(chan answer, len(resolvers))
	for _, r := range resolvers {
		go func() {
			list, err := askAt(ctx, dial, r, name, kind)
			ch <- answer{list, err}
		}()
	}
	for range resolvers {
		if a := <-ch; a.err == nil {
			return a.list, nil
		} else {
			err = a.err
		}
	}
	return
}

func askAt(ctx context.Context, dial dialFunc, resolver, name string, kind uint16) (out []string, err error) {
	c := httpClient(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, resolver+":443")
	}, true, 3*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://cloudflare-dns.com/dns-query?type=%d&name=%s", kind, url.QueryEscape(name)), nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/dns-json")
	res, err := c.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var a struct {
		Status int
		Answer []struct {
			Type uint16
			Data string
		}
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&a); err != nil {
		return
	}
	if res.StatusCode != 200 || a.Status != dns.RcodeSuccess && a.Status != dns.RcodeNameError { // the servers for some names do not answer everybody
		return nil, errors.New("no answer for this name")
	}
	for _, x := range a.Answer {
		if x.Type == kind {
			out = append(out, strings.Trim(x.Data, `"`))
		}
	}
	return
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
