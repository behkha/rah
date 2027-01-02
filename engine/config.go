package engine

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Config is one of the person's configs with everything known about where it can be reached. Links that differ only in
// their Cloudflare address are one Config.
type Config struct {
	Key   string
	Name  string
	Link  *Link
	Front bool
	Addrs []string // Cloudflare addresses from the links, or the server's own address
	Land  string   // the country its name speaks of, empty when it speaks of none
}

// direct says that it leads to a server of its own, past Cloudflare, and that the address is known.
func (c *Config) direct() bool { return !c.Front && len(c.Addrs) > 0 }

var (
	flags      = regexp.MustCompile(`[\x{1F1E6}-\x{1F1FF}]{2}`) // a flag is two letters of a kind of their own
	shortNames = map[string]string{"USA": "US", "UK": "GB", "UAE": "AE"}
)

// land reads the country out of a config's name: from a flag, else from a country's name, else from its code in capitals.
func land(name string) string {
	var found []string
	for _, f := range flags.FindAllString(name, -1) {
		r := []rune(f)
		code := string([]rune{r[0] - 0x1F1E6 + 'A', r[1] - 0x1F1E6 + 'A'})
		found = append(found, first(countryNames[code], code))
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) })
	for i, w := range words {
		for _, n := range countryNames {
			if strings.EqualFold(w, n) || i > 0 && strings.EqualFold(words[i-1]+" "+w, n) {
				found = append(found, n)
			}
		}
	}
	for _, w := range words {
		found = append(found, countryNames[first(shortNames[w], w)])
	}
	for _, n := range found {
		if n != "" && n != countryNames["IR"] { // beside another country it is the relay on the way, not where the config leads
			return n
		}
	}
	return first(found...)
}

// serverNames looks up the servers of links that go by a name, without those in known, which were asked for before.
func serverNames(ctx context.Context, links []*Link, plain dialFunc, known map[string][]string) map[string][]string {
	type answer struct {
		name  string
		addrs []string
	}
	names, ch, n := map[string][]string{}, make(chan answer), 0
	for _, l := range links {
		if _, seen := names[l.Address]; isIP(l.Address) || l.zone != "" || seen {
			continue
		}
		if list, asked := known[l.Address]; asked {
			names[l.Address] = list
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
	return names
}

// gather groups links into configs. names are the addresses of their servers, resolved the ones known from an earlier start.
func gather(links []*Link, names map[string][]string, resolved map[string]string) []*Config {
	var out []*Config
	byKey := map[string]*Config{}
	for _, l := range links {
		addrs := []string{l.Address}
		if !isIP(l.Address) && l.zone == "" {
			addrs = names[l.Address]
			if len(addrs) == 0 && resolved[l.Address] != "" {
				addrs = []string{resolved[l.Address]}
			}
		}
		// Unknown address on a Cloudflare port with a domain: treat as fronted, any Cloudflare address will do.
		front := l.CanFront() && (len(addrs) == 0 || slices.ContainsFunc(addrs, isCloudflare))
		key := l.Key()
		c := byKey[key]
		if c == nil {
			c = &Config{Key: key, Name: l.Name, Link: l, Front: front, Land: land(l.Name)}
			byKey[key] = c
			out = append(out, c)
		} else if c.Name != l.Name {
			c.Name = l.Label() // one config under several names
		}
		if isIP(l.Address) || !front { // for a config inside name lookups the zone stands for the address
			for _, a := range addrs {
				if !slices.Contains(c.Addrs, a) {
					c.Addrs = append(c.Addrs, a)
				}
			}
		}
	}
	// Two configs of the same name cannot be told apart in a list.
	taken := map[string]bool{}
	for _, c := range out {
		name := c.Name
		for n := 2; taken[c.Name]; n++ {
			c.Name = fmt.Sprintf("%s %d", name, n)
		}
		taken[c.Name] = true
	}
	return out
}
