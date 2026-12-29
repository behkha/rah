package engine

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// What a rule is about, and the ways it can send that.
const (
	RuleApp     = "app"
	RuleSite    = "site"
	RuleAddress = "address"

	WayTunnel = "tunnel"
	WayDirect = "direct" // past the tunnel
	WayBlock  = "block"
)

// exits are the core's outbounds for the ways.
var exits = map[string]string{WayTunnel: "proxy", WayDirect: "direct", WayBlock: "block",
	"tunnel2": "proxy2", "tunnel3": "proxy3", "tunnel4": "proxy4", "tunnel5": "proxy5"} // see extraWays

// Rule gives an app, a site or a range of addresses a way of its own. Each has one at most, so nobody has to put them in order:
// StartLive lets the one decide that says the most about where something goes.
type Rule struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`            // Telegram.app, chrome.exe, curl; example.com, with every name that ends in it; 10.0.0.0/8
	Title string `json:"title,omitempty"` // what the window calls it, where that is something else
	Way   string `json:"way"`
}

// The helper takes a request of 256 KB, and the longest names fill half of that.
const mostRules = 500

var (
	errNoPlace = errors.New("this is not a site or an address")
	errNoApp   = errors.New("this is not the name of an app")
)

// tidied is a rule in the one form in which rules are stored and compared, or an error when it says something the app does not
// know. The helper asks this again: to the core the name of a site or an address could also be a pattern or name a file to read.
func (r Rule) tidied() (Rule, error) {
	if exits[r.Way] == "" {
		return r, errors.New("the rule has no way")
	}
	var err error
	switch r.Kind {
	case RuleApp:
		r.Name, err = appName(r.Name)
	case RuleSite:
		r.Name, err = siteName(r.Name)
	case RuleAddress:
		r.Name, err = addressName(r.Name)
	default:
		err = errors.New("the rule is about something unknown")
	}
	return r, err
}

// appName is what a rule calls an app: its bundle on a Mac, its file elsewhere. A path is cut down to that. Apps move with their
// updates, and macOS runs Safari from another place than the one it shows.
func appName(s string) (string, error) {
	s = strings.TrimRight(strings.Trim(strings.TrimSpace(s), `"'`), `/\`)
	s = s[strings.LastIndexAny(s, `/\`)+1:]
	if s == "" || len(s) > 255 || !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return "", errNoApp
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(s), ".exe") {
		s += ".exe"
	}
	return s, nil
}

// siteNames writes a name in small letters, and one in another alphabet the way programs ask for it. It lets through what
// browsers let through.
var siteNames = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false), idna.CheckHyphens(false))

func siteName(s string) (string, error) {
	name, err := siteNames.ToASCII(strings.Trim(s, "."))
	if err != nil || len(name) > 253 {
		return "", errNoPlace
	}
	digits := false
	for _, part := range strings.Split(name, ".") {
		if part == "" || len(part) > 63 || strings.Trim(part, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return "", errNoPlace
		}
		digits = strings.Trim(part, "0123456789") == ""
	}
	if digits { // at the end no name has them: it is an address with a mistake in it
		return "", errNoPlace
	}
	return name, nil
}

func addressName(s string) (string, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone("").String(), nil
	}
	p, err := netip.ParsePrefix(s)
	switch {
	case err != nil || p.Addr().Is4In6():
		return "", errNoPlace
	case p.Bits() == 0:
		return "", errors.New("this is every address there is")
	case p.IsSingleIP():
		return p.Addr().String(), nil
	}
	return p.Masked().String(), nil
}

// places reads the sites and addresses in a text, one to a line or with commas or spaces between them.
func places(text string) (list []Rule, bad []BadLine) {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // lists from elsewhere have remarks in them
		}
		for _, word := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) }) {
			if r, err := place(word); err != nil {
				bad = append(bad, BadLine{Name: word, Reason: err.Error()})
			} else if !slices.ContainsFunc(list, r.same) {
				list = append(list, r)
			}
		}
	}
	return
}

// place reads one site or address the way people have it: https://www.example.com/page, *.example.com, example.com:8443,
// 10.0.0.0/8. A whole ending needs its dot, .ir, or a slip of the pen would be one.
func place(word string) (Rule, error) {
	if name, err := addressName(word); err != errNoPlace {
		return Rule{Kind: RuleAddress, Name: name}, err
	}
	host := word
	if u, err := url.Parse(word); err == nil && u.Host != "" {
		host = u.Host
	}
	host, _, _ = strings.Cut(host, "/")
	if a, err := netip.ParseAddrPort(host); err == nil {
		host = a.Addr().String()
	}
	if name, err := addressName(strings.Trim(host, "[]")); err == nil {
		return Rule{Kind: RuleAddress, Name: name}, nil
	}
	host, _, _ = strings.Cut(host, ":")
	ending := strings.HasPrefix(host, ".") || strings.HasPrefix(host, "*.")
	name, err := siteName(strings.TrimPrefix(host, "*"))
	if err != nil || !ending && !strings.Contains(name, ".") {
		return Rule{}, errNoPlace
	}
	if short, ok := strings.CutPrefix(name, "www."); ok && strings.Contains(short, ".") { // who copies this means the site
		name = short
	}
	return Rule{Kind: RuleSite, Name: name}, nil
}

func (r Rule) same(o Rule) bool { return r.Kind == o.Kind && strings.EqualFold(r.Name, o.Name) }

// label is what the window calls it.
func (r Rule) label() string {
	switch r.Kind {
	case RuleApp:
		return first(r.Title, strings.TrimSuffix(strings.TrimSuffix(r.Name, ".app"), ".exe"), r.Name)
	case RuleSite:
		name, _ := idna.ToUnicode(r.Name)
		if !strings.Contains(name, ".") { // a whole ending
			name = "." + name
		}
		return name
	}
	return r.Name
}

// sameWay are sites, or addresses, that go one way.
type sameWay struct {
	way   string
	names []string
}

// domains are sites the way the core's rules want them: each with every name that ends in it.
func (g sameWay) domains() []string {
	out := make([]string, len(g.names))
	for i, n := range g.names {
		out[i] = "domain:" + n
	}
	return out
}

// narrowFirst groups the rules of one kind for the core, where the first group that fits decides: the narrower a name, the
// earlier. Two names of one width never fit the same place. So they can be sorted by way, and the groups are few.
func narrowFirst(rules []Rule, kind string) (out []sameWay) {
	width := func(r Rule) int {
		if kind == RuleSite {
			return -strings.Count(r.Name, ".")
		}
		if _, bits, ok := strings.Cut(r.Name, "/"); ok {
			n, _ := strconv.Atoi(bits)
			return -n
		}
		return -128 // a single address
	}
	list := slices.DeleteFunc(slices.Clone(rules), func(r Rule) bool { return r.Kind != kind })
	slices.SortStableFunc(list, func(x, y Rule) int { return cmp.Or(width(x)-width(y), cmp.Compare(x.Way, y.Way)) })
	for _, r := range list {
		if len(out) == 0 || out[len(out)-1].way != r.Way {
			out = append(out, sameWay{way: r.Way})
		}
		last := &out[len(out)-1]
		last.names = append(last.names, r.Name)
	}
	return
}

// rest is the way of everything that no rule is about.
func (s Spec) rest() string {
	if s.RestDirect {
		return WayDirect
	}
	return WayTunnel
}

// tunnels says whether a site goes through the main tunnel for an app without a rule.
func (s Spec) tunnels(site string) bool {
	for _, g := range narrowFirst(s.Rules, RuleSite) {
		if slices.ContainsFunc(g.names, func(n string) bool { return site == n || strings.HasSuffix(site, "."+n) }) {
			return g.way == WayTunnel
		}
	}
	return s.rest() == WayTunnel
}

// ---- wishes ----

// SetRules sends apps, sites and addresses one way from now on. Without a way they go like everything else again.
func (a *App) SetRules(list []Rule, way string) (err error) {
	for i, r := range list {
		r.Way = first(way, WayDirect) // where it is taken away, any will do
		if r, err = r.tidied(); err != nil {
			return err
		}
		if r.Title = tidyTitle(r.Title); r.Title == (Rule{Kind: r.Kind, Name: r.Name}).label() {
			r.Title = ""
		}
		list[i] = r
	}
	changed, count := false, 0
	saved := a.store.change(func(d *data) {
		if slices.Contains(extraWays, way) && !slices.ContainsFunc(d.Tunnels, func(t Extra) bool { return t.Way == way }) {
			err = errors.New("this tunnel is gone")
			return
		}
		next := slices.DeleteFunc(slices.Clone(d.Rules), func(r Rule) bool { return slices.ContainsFunc(list, r.same) })
		for _, r := range list {
			if way != "" && !slices.ContainsFunc(next, r.same) {
				next = append(next, r)
			}
		}
		if count = len(next); count > mostRules {
			err = fmt.Errorf("%d are too many, there can be %d", count, mostRules)
			return
		}
		kinds := []string{RuleApp, RuleSite, RuleAddress}
		slices.SortStableFunc(next, func(x, y Rule) int {
			return cmp.Or(slices.Index(kinds, x.Kind)-slices.Index(kinds, y.Kind),
				cmp.Compare(strings.ToLower(x.label()), strings.ToLower(y.label())))
		})
		if changed = !slices.Equal(next, d.Rules); changed {
			d.Rules = next
		}
	})
	if err = cmp.Or(err, saved); err == nil && changed {
		note("rules: %d changed to %s, %d in all", len(list), first(way, "none"), count)
		a.remake(func() {})
	}
	return err
}

// checkPlaces looks at typed sites and addresses without storing them.
func (a *App) checkPlaces(text string) (r Answer) {
	list, bad := places(text)
	a.store.read(func(d *data) {
		for _, x := range list {
			if slices.ContainsFunc(d.Rules, x.same) {
				r.Known++
			}
		}
	})
	r.Count, r.Bad = len(list), bad
	return
}

// listApps are the apps on this computer, as rules without a way.
func listApps() []Rule {
	var out []Rule
	for _, r := range programs() {
		r.Kind = RuleApp
		if r.Title = r.label(); r.Title != "Rah" && !slices.ContainsFunc(out, r.same) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(x, y Rule) int { return cmp.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title)) })
	return out
}
