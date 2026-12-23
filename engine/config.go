package engine

import (
	"context"
	"slices"
)

// Config is one of the person's configs with everything known about where it can be reached. Links that differ only in
// their Cloudflare address are one Config.
type Config struct {
	Key   string
	Name  string
	Link  *Link
	Front bool
	Addrs []string // Cloudflare addresses from the links, or the server's own address
}

// gather groups links into configs. plain is used to look up server names and may be nil when offline.
func gather(ctx context.Context, links []*Link, plain dialFunc, resolved map[string]string) []*Config {
	names := map[string][]string{}
	if plain != nil {
		type answer struct {
			name  string
			addrs []string
		}
		ch, n := make(chan answer), 0
		for _, l := range links {
			if _, seen := names[l.Address]; isIP(l.Address) || seen {
				continue
			}
			names[l.Address] = nil
			n++
			go func(name string) { ch <- answer{name, lookup(ctx, plain, name)} }(l.Address)
		}
		for range n {
			a := <-ch
			names[a.name] = a.addrs
		}
	}
	var out []*Config
	byKey := map[string]*Config{}
	for _, l := range links {
		addrs := []string{l.Address}
		if !isIP(l.Address) {
			addrs = names[l.Address]
			if len(addrs) == 0 && resolved[l.Address] != "" {
				addrs = []string{resolved[l.Address]}
			}
		}
		// Unknown address on a Cloudflare port with a domain: treat as fronted, any Cloudflare address will do.
		front := l.CanFront() && (len(addrs) == 0 || slices.ContainsFunc(addrs, isCloudflare))
		key := l.Key(front)
		c := byKey[key]
		if c == nil {
			c = &Config{Key: key, Name: l.Name, Link: l, Front: front}
			byKey[key] = c
			out = append(out, c)
		} else if c.Name != l.Name {
			c.Name = l.Label() // one config under several names
		}
		if isIP(l.Address) || !front {
			for _, a := range addrs {
				if !slices.Contains(c.Addrs, a) {
					c.Addrs = append(c.Addrs, a)
				}
			}
		}
	}
	// Two configs of the same name cannot be told apart in a list.
	seen := map[string]int{}
	for _, c := range out {
		seen[c.Name]++
		if n := seen[c.Name]; n > 1 {
			c.Name = c.Name + " " + string(rune('0'+min(n, 9)))
		}
	}
	return out
}
