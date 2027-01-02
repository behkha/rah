package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// View is everything the window shows.
type View struct {
	N        int        `json:"n"`
	Version  string     `json:"version"`
	Phase    string     `json:"phase"`
	Want     bool       `json:"want"`    // it is meant to be on, and gets there by itself
	Covers   string     `json:"covers"`  // what the running connection covers: whole, browsers
	Line     string     `json:"line"`    // the kind of line it has: wifi, cable, mobile, or none
	Here     *Place     `json:"here"`    // the address of the line
	There    *Place     `json:"there"`   // the one the running connection comes from
	Leak     *Leak      `json:"leak"`    // who hears the names meanwhile
	Sites    []Seen     `json:"sites"`   // what sites see, for those on the person's list
	Tongues  []string   `json:"tongues"` // the languages that browsers can tell them
	Network  *NetView   `json:"network"`
	Now      *NowView   `json:"now"`
	Find     *Progress  `json:"find"`
	Note     *Note      `json:"note"`
	Configs  []ConfView `json:"configs"`
	Checked  *time.Time `json:"checked"`
	Pinned   bool       `json:"pinned"`
	Whole    bool       `json:"whole"`
	Mode     string     `json:"mode"` // what the person wants covered: vpn, system, proxy
	Door     DoorView   `json:"door"` // the proxy of the third
	Iran     bool       `json:"iran"`
	Rules    []Rule     `json:"rules"`   // apps, sites and addresses with a way of their own
	Rest     bool       `json:"rest"`    // everything else skips the tunnel
	Tunnels  []TunView  `json:"tunnels"` // beside the main one
	Lend     bool       `json:"lend"`    // one without a way through uses the main one
	Move     bool       `json:"move"`
	DNS      string     `json:"dns"`
	OwnDNS   []string   `json:"ownDns"` // the computer's own name servers
	Networks []NetView  `json:"networks"`
	Subs     []SubView  `json:"subs"`
	Takes    [2]float64 `json:"takes"`           // seconds a search takes: at least, and more for each config
	Fronts   bool       `json:"fronts"`          // some config goes through Cloudflare, so looking for open addresses makes sense
	Update   *UpdView   `json:"update"`          // a newer version of the app
	Look     bool       `json:"look"`            // it looks for one by itself
	Other    string     `json:"other,omitempty"` // another VPN that is on
}

// DoorView leaves the password out: the window asks for it when it shows the form.
type DoorView struct {
	HTTP   bool   `json:"http"`
	IP     string `json:"ip"` // where to reach it: 127.0.0.1, or the address on the network for other devices
	Port   int    `json:"port"`
	Locked bool   `json:"locked"` // it asks for a password
	Shared bool   `json:"shared"` // other devices can use it
}

type TunView struct {
	Way     string   `json:"way"`
	Name    string   `json:"name"`
	Configs []string `json:"configs"`
	State   string   `json:"state"`            // on, trying, waiting, main; off while there is no connection
	Config  string   `json:"config,omitempty"` // the name of the one in use
	There   *Place   `json:"there,omitempty"`  // where it comes out
	Leak    string   `json:"leak,omitempty"`   // who hears the names of what goes through it, a state of Leak
}

type SubView struct {
	Key   string `json:"key"` // its address
	Name  string `json:"name"`
	Links int    `json:"links"` // how many it has brought, those that are also elsewhere included
}

type UpdView struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	State   string `json:"state"` // out, loading, installing
	Size    int64  `json:"size"`
	Got     int64  `json:"got"`
	Trouble string `json:"trouble,omitempty"`
}

type NetView struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Color string `json:"color"`
	Place string `json:"place"`
	Kind  string `json:"kind,omitempty"`
	Known bool   `json:"known"`
	Best  string `json:"best,omitempty"`
	Here  bool   `json:"here"`
}

type NowView struct {
	Config string  `json:"config"`
	Name   string  `json:"name"`
	Down   float64 `json:"down"`
	Up     float64 `json:"up"`
	Open   float64 `json:"open"`
}

type ConfView struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	State   string  `json:"state"` // ok, silent, new; during a search the state of the search
	Down    float64 `json:"down"`
	Up      float64 `json:"up"`
	Open    float64 `json:"open"`
	Drops   bool    `json:"drops"`
	Current bool    `json:"current"`
	Pinned  bool    `json:"pinned"`
	Setup   string  `json:"setup,omitempty"` // the settings found for it here, in technical words
	Other   bool    `json:"other,omitempty"` // it works on another network
	Sub     string  `json:"sub,omitempty"`   // the subscription it came with, empty when it was added by hand
	Land    string  `json:"land,omitempty"`  // the country in its name
	Kind    string  `json:"kind"`            // WebSocket, REALITY
	Chosen  bool    `json:"chosen"`          // searches look at it
	Ping    int     `json:"ping,omitempty"`  // milliseconds, -1 when there was no answer
	Pinging bool    `json:"pinging,omitempty"`
}

// State takes a snapshot for the window.
func (a *App) State() View {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := View{N: a.version, Version: Version, Phase: a.phase, Want: a.want, Covers: a.covers, Find: a.progress, Note: a.note, Configs: []ConfView{}, Networks: []NetView{}, Subs: []SubView{}, Rules: []Rule{}, Tunnels: []TunView{}, Other: a.other, OwnDNS: a.ownDNS, Tongues: a.tongues, Takes: searchTakes, Fronts: a.fronts()}
	if a.haveLine {
		v.Line = a.line.Kind
	}
	if a.online() && a.id.IP != "" {
		v.Here = &Place{a.id.IP, a.id.Country}
	}
	if a.phase == On {
		v.There, v.Leak = a.there, a.leak
	}
	n, known := a.store.network(a.id.Key)
	if a.id.Key != "" && (a.id.Key != cutOff.Key || a.phase == On || a.phase == Connecting) { // without a way through, all there is to say is that
		v.Network = &NetView{Key: a.id.Key, Name: first(n.Name, a.id.Name), Color: first(n.Color, a.id.Color), Place: n.Place,
			Kind: a.line.Kind, Known: known && len(n.Picks) > 0}
	}
	a.store.read(func(d *data) {
		v.Whole, v.Mode = !d.Browsers, d.mode()
		v.Sites = a.views(d.sites())
		door := d.door()
		v.Door = DoorView{HTTP: door.HTTP, IP: first(door.at(a.line).IP, home), Port: door.Port, Locked: door.User != "", Shared: door.Share}
		v.Iran, v.Rest, v.Move, v.DNS, v.Look = d.IranDirect, d.RestDirect, !d.Stay, d.DNS, !d.NoLook
		for _, r := range d.Rules {
			r.Title = r.label()
			v.Rules = append(v.Rules, r)
		}
		v.Lend = d.Lend
		for _, t := range d.Tunnels {
			x := TunView{Way: t.Way, Name: t.Name, Configs: slices.DeleteFunc(slices.Clone(t.Configs), func(k string) bool { return a.config(k) == nil }), State: Off}
			if s := a.sides[t.Way]; a.phase == On {
				if x.State = first(s.state, SideTrying); a.config(s.config) != nil {
					x.Config = a.config(s.config).Name
				}
				if e := a.ends[t.Way]; s.state == SideOn && e.route == s.route {
					x.There = e.at
				}
				x.Leak = sideLeak(a.leak, d.Rules, t.Way)
			}
			v.Tunnels = append(v.Tunnels, x)
		}
		if r := d.Release; r != nil && newer(r.Version, Version) {
			state := "out"
			if a.update.placing {
				state = "installing"
			} else if a.update.end != nil {
				state = "loading"
			}
			v.Update = &UpdView{r.Version, r.Notes, state, r.Size, a.update.got.Load(), a.update.trouble}
		}
		names := map[string]int{}
		for _, u := range d.Subs {
			name := d.subName(u)
			if names[name]++; names[name] > 1 { // two accounts at one provider
				name += " " + strconv.Itoa(names[name])
			}
			v.Subs = append(v.Subs, SubView{u, name, len(d.SubLinks[u])})
		}
		for _, x := range d.Networks {
			nv := NetView{Key: x.Key, Name: x.Name, Color: x.Color, Place: x.Place, Known: len(x.Picks) > 0, Here: x.Key == a.id.Key}
			if len(x.Picks) > 0 {
				nv.Best = x.Picks[0].Name
			}
			v.Networks = append(v.Networks, nv)
		}
	})
	slices.SortFunc(v.Networks, func(x, y NetView) int {
		return cmp.Or(b2i(y.Here)-b2i(x.Here), cmp.Compare(x.Name, y.Name))
	})
	if !n.Checked.IsZero() {
		v.Checked = &n.Checked
	}
	v.Pinned = n.Pinned != ""
	if a.now != nil {
		v.Now = &NowView{a.now.Config, a.now.Name, a.now.M.Down, a.now.M.Up, a.now.M.Open}
		if c := a.config(a.now.Config); c != nil {
			v.Now.Name = c.Name
		}
	}
	seen, chosen := map[string]bool{}, map[string]bool{}
	take, _ := a.chosen()
	for _, c := range take {
		chosen[c.Key] = true
	}
	setups, elsewhere := map[string]string{}, a.store.elsewhere(a.id.Key)
	for _, p := range slices.Backward(n.Picks) {
		setups[p.Config] = p.Setup.Words()
	}
	row := func(c *Config, state string, m Measure) {
		if seen[c.Key] {
			return
		}
		seen[c.Key] = true
		v.Configs = append(v.Configs, ConfView{Key: c.Key, Name: c.Name, State: state, Down: m.Down, Up: m.Up, Open: m.Open,
			Drops:   m.Fails > 0,
			Current: a.now != nil && a.phase == On && a.now.Config == c.Key, Pinned: n.Pinned == c.Key, Setup: setups[c.Key], Other: elsewhere[c.Key],
			Sub: c.Link.Sub, Land: c.Land, Kind: c.Link.Kind(), Chosen: chosen[c.Key], Ping: a.pings[c.Key].ms, Pinging: a.pings[c.Key].wait})
	}
	if a.progress != nil {
		rows := slices.Clone(a.progress.Rows)
		rank := map[string]int{"racing": 0, "done": 0, "passed": 1, "trying": 2, "waiting": 3, "silent": 4}
		slices.SortStableFunc(rows, func(x, y Row) int {
			return cmp.Or(rank[x.State]-rank[y.State], cmp.Compare(y.M.Down, x.M.Down))
		})
		for _, r := range rows {
			if c := a.config(r.Config); c != nil {
				row(c, r.State, r.M)
			}
		}
	}
	for _, p := range n.Picks {
		if c := a.config(p.Config); c != nil {
			row(c, "ok", p.M)
		}
	}
	rest := a.configs
	if a.pinging == nil { // while answers come in, the rows stay where they are
		rest = slices.Clone(rest)
		rank := func(c *Config) int { // the quickest first, then those that were not asked, then those without an answer
			ms := a.pings[c.Key].ms
			if ms > 0 {
				return ms - 1e6
			}
			return -ms
		}
		slices.SortStableFunc(rest, func(x, y *Config) int { return rank(x) - rank(y) })
	}
	for _, c := range rest {
		if !slices.Contains(n.Dead, c.Key) {
			row(c, "new", Measure{})
		}
	}
	for _, c := range rest {
		row(c, "silent", Measure{})
	}
	return v
}

// Ask is one command from the window.
type Ask struct {
	Do    string   `json:"do"`
	Text  string   `json:"text"`
	Key   string   `json:"key"`
	Keys  []string `json:"keys"` // several configs
	On    bool     `json:"on"`
	Name  string   `json:"name"`
	Place string   `json:"place"`
	Color string   `json:"color"`
	Rules []Rule   `json:"rules"`
	Way   string   `json:"way"`
	Door  *Door    `json:"door"`
}

// Answer is what a command gives back.
type Answer struct {
	Error string    `json:"error,omitempty"`
	Text  string    `json:"text,omitempty"`
	Count int       `json:"count"`
	Known int       `json:"known"`
	Subs  int       `json:"subs"`
	Bad   []BadLine `json:"bad,omitempty"`
	// Network is the name of the network a phone link was made for, if the config has passed on it.
	Network string `json:"network,omitempty"`
	// Fragment is what to set in another app when the route needs a split hello and the link cannot say so.
	Fragment string `json:"fragment,omitempty"`
	Mux      int    `json:"mux,omitempty"`
	Door     *Door  `json:"door,omitempty"`
	Apps     []Rule `json:"apps,omitempty"` // the apps on this computer, as rules without a way
}

// Do carries out a command. Slow ones go on in the background; their progress shows in the state.
func (a *App) Do(ctx context.Context, q Ask) (r Answer) {
	fail := func(err error) Answer { return Answer{Error: capital(err.Error()) + "."} }
	about := ""
	a.mu.Lock()
	if c := a.config(q.Key); c != nil {
		about = " " + c.label()
	}
	a.mu.Unlock()
	switch {
	case q.Do == "iran" || q.Do == "rest" || q.Do == "lend" || q.Do == "move" || q.Do == "updates":
		about = map[bool]string{true: " on", false: " off"}[q.On]
	case q.Do == "mode":
		about = " " + q.Text
	case len(q.Keys) > 0:
		about = fmt.Sprintf(" with %d configs", len(q.Keys))
	}
	switch q.Do {
	case "mode", "setdoor", "iran", "rest", "lend", "borrow", "move", "find", "scan", "stopfind", "all", "ping", "endping", "add", "remove", "removesub", "use", "best", "dns", "forget", "updates", "look", "update", "stopfetch", "see", "addsites", "removesite":
		note("asked for %s%s", q.Do, about)
	}
	switch q.Do {
	case "connect":
		a.Connect()
	case "retry":
		a.Retry()
	case "disconnect":
		a.Disconnect()
	case "find":
		if len(q.Keys) > 0 {
			a.Choose(q.Keys)
			a.StopFind() // one that looks at others
		}
		a.Find()
	case "scan": // the second way to search, see open.go
		if len(q.Keys) > 0 {
			a.Choose(q.Keys)
		}
		a.Scan(q.On)
	case "all": // on this network the others as well, after none of the chosen ones got through. Elsewhere the choice stays
		a.mu.Lock()
		here, waits := a.id.Key, a.want && a.phase != On
		a.mu.Unlock()
		a.store.change(func(d *data) {
			if n := d.Networks[here]; n != nil {
				n.All = true
			}
		})
		if a.StopFind(); waits {
			a.Retry()
		} else {
			a.Find()
		}
	case "stopfind":
		a.StopFind()
	case "ping":
		if err := a.Ping(q.Keys); err != nil {
			return fail(err)
		}
	case "endping":
		a.EndPing()
	case "dismiss":
		a.set(func() { a.note = nil })
	case "check":
		return a.check(q.Text)
	case "add":
		return a.add(ctx, q.Text)
	case "remove":
		a.remove(func(c *Config) bool { return c.Key == q.Key || slices.Contains(q.Keys, c.Key) })
	case "use", "best":
		a.mu.Lock()
		id := a.id
		a.mu.Unlock()
		if id.Key == "" {
			return fail(errors.New("there is no network at the moment"))
		}
		a.store.change(func(d *data) { d.network(id).Pinned = q.Key; d.WasOn = true })
		a.remake(func() { a.want = true })
	case "mode":
		if err := a.setMode(q.Text); err != nil {
			return fail(err)
		}
	case "door":
		a.store.read(func(d *data) { door := d.door(); r.Door = &door })
		return r
	case "setdoor":
		if q.Door == nil {
			return fail(errors.New("there is no proxy to set"))
		}
		if err := a.setDoor(*q.Door); err != nil {
			return fail(err)
		}
	case "ownnames":
		a.lookAtNames()
	case "see":
		if err := a.See(); err != nil {
			return fail(err)
		}
	case "addsites":
		return a.AddSites(q.Text)
	case "removesite":
		a.RemoveSite(q.Key)
	case "outside": // the window is looked at, or the person asks to check again
		a.LookOutside(q.On)
	case "iran":
		a.store.change(func(d *data) { d.IranDirect = q.On })
		a.remake(func() {})
	case "rest":
		a.store.change(func(d *data) { d.RestDirect = q.On })
		a.remake(func() {})
	case "tunnel": // makes one, or changes the one with that key
		way, err := a.SetTunnel(q.Key, q.Name, q.Keys)
		if err != nil {
			return fail(err)
		}
		return Answer{Text: way}
	case "untunnel":
		if err := a.RemoveTunnel(q.Key); err != nil {
			return fail(err)
		}
	case "borrow":
		a.Borrow(q.Key)
	case "lend":
		a.store.change(func(d *data) { d.Lend = q.On })
		a.set(func() { a.lent = nil })
		a.nudge()
	case "rules": // a way for some apps, sites and addresses, and for those in a text. None takes theirs away
		list, _ := places(q.Text)
		if err := a.SetRules(append(q.Rules, list...), q.Way); err != nil {
			return fail(err)
		}
	case "places":
		return a.checkPlaces(q.Text)
	case "apps":
		return Answer{Apps: listApps()}
	case "move":
		a.store.change(func(d *data) { d.Stay = !q.On })
		a.set(func() {})
	case "dns":
		said, err := a.tryDNS(ctx, q.Text)
		if err != nil {
			return fail(err)
		}
		a.store.change(func(d *data) { d.DNS = strings.TrimSpace(q.Text) })
		a.remake(func() {})
		return Answer{Text: said}
	case "network":
		a.store.change(func(d *data) {
			if n := d.Networks[q.Key]; n != nil {
				n.Name, n.Place, n.Color = first(strings.TrimSpace(q.Name), n.Name), strings.TrimSpace(q.Place), first(q.Color, n.Color)
			}
		})
		a.set(func() {})
	case "forget":
		a.mu.Lock()
		id := a.id
		if a.find != nil && a.find.key == q.Key {
			a.find.end()
			a.progress = nil
		}
		a.mu.Unlock()
		a.store.change(func(d *data) {
			delete(d.Networks, q.Key)
			if q.Key == id.Key && q.Key != "" {
				d.network(id) // the one in use starts afresh
			}
		})
		a.set(func() { a.now = a.standing() })
	case "removesub":
		a.removeSub(q.Key)
	case "phone":
		return a.forPhone(ctx, q.Key)
	case "updates":
		a.store.change(func(d *data) { d.NoLook, d.Looked = !q.On, time.Time{} }) // switched on again it asks at once
		if a.set(func() { a.update.asked = time.Time{} }); !q.On {
			a.keepRelease(nil)
		}
	case "look":
		if err := a.Look(ctx); err != nil {
			return fail(err)
		}
	case "update":
		a.Update()
	case "stopfetch":
		a.StopFetch()
	default:
		return fail(errors.New("unknown command"))
	}
	return
}

// forPhone is a config the way it works here, for a phone on the same network.
func (a *App) forPhone(ctx context.Context, key string) Answer {
	a.mu.Lock()
	c, id, now := a.config(key), a.id, a.now
	a.mu.Unlock()
	if c == nil {
		return Answer{Error: "This config is gone."}
	}
	n, _ := a.store.network(id.Key)
	picks := n.Picks
	if now != nil { // the running route may be on another address than the best one
		picks = append([]Pick{*now}, picks...)
	}
	p, out := Pick{Config: key}, Answer{}
	if i := slices.IndexFunc(picks, func(x Pick) bool { return x.Config == key }); i >= 0 {
		p, out.Network = picks[i], first(n.Name, id.Name)
	}
	r, _ := a.route(ctx, p)
	out.Text, out.Mux = r.ForOtherApps(strings.TrimSpace(out.Network+" "+c.Name)), r.Setup.Mux // a phone lists all networks' configs together
	if f := r.Setup.fragment(); f != nil && c.Link.Protocol == "vmess" {
		out.Fragment = fmt.Sprintf("%v, length %v, interval %v", f["packets"], f["length"], f["delay"])
	}
	return out
}

// ---- adding and removing configs ----

// splitSubs takes the subscription addresses out of a text. Only https: on the open line anybody between could put in
// servers of their own.
func splitSubs(text string) (subs []string, rest string, bad []BadLine) {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		switch t := strings.TrimSpace(l); {
		case strings.HasPrefix(t, "https://"):
			subs = append(subs, t)
		case strings.HasPrefix(t, "http://"):
			host, _, _ := strings.Cut(t[7:], "/")
			bad = append(bad, BadLine{Name: host, Reason: "a subscription needs an https:// address"})
		default:
			keep = append(keep, l)
		}
	}
	return subs, strings.Join(keep, "\n"), bad
}

// check looks at pasted text without storing it.
func (a *App) check(text string) (r Answer) {
	subs, rest, unsafe := splitSubs(text)
	links, bad := ParseLinks(rest)
	have := map[string]bool{}
	a.store.read(func(d *data) {
		for _, l := range d.Links {
			have[l] = true
		}
	})
	for _, l := range links {
		if have[l.Raw] {
			r.Known++
		}
	}
	r.Count, r.Subs, r.Bad = len(links)-r.Known, len(subs), append(unsafe, bad...)
	return
}

// add stores the configs in a text, then loads its subscriptions. One that does not load is kept and tried again later.
func (a *App) add(ctx context.Context, text string) (r Answer) {
	r = a.check(text)
	subs, rest, _ := splitSubs(text)
	links, _ := ParseLinks(rest)
	err := a.store.change(func(d *data) {
		for _, l := range links {
			if !slices.Contains(d.Links, l.Raw) {
				d.Links = append(d.Links, l.Raw)
			}
			d.Hidden = slices.DeleteFunc(d.Hidden, func(h string) bool { return h == l.Raw })
			if keys, some := d.Chosen[""]; some && !slices.Contains(keys, l.Key()) { // what is added now is meant to be tried
				d.Chosen[""] = append(keys, l.Key())
			}
		}
		for i, u := range subs {
			addr, _, _ := strings.Cut(u, "#")
			if k := slices.IndexFunc(d.Subs, func(s string) bool { s, _, _ = strings.Cut(s, "#"); return s == addr }); k >= 0 {
				subs[i] = d.Subs[k] // here already, perhaps under another name
			} else {
				d.Subs = append(d.Subs, u)
			}
		}
	})
	if err != nil {
		return Answer{Error: "The configs could not be saved: " + err.Error() + "."}
	}
	for _, u := range subs {
		got, name, err := a.fetchSub(ctx, u)
		if err != nil {
			r.Error = "The subscription did not load: " + err.Error() + ". It is tried again later."
			continue
		}
		r.Count += len(got)
		a.store.change(func(d *data) { d.SubLinks[u], d.SubNames[u] = got, name })
	}
	a.reload(ctx, newNames)
	return
}

// Import takes in the configs of the file that comes with the installer, if there are none yet. It says whether the
// file is done with.
func (a *App) Import(ctx context.Context, text string) bool {
	if a.HasConfigs() {
		return true
	}
	r := a.add(ctx, text)
	if !a.HasConfigs() {
		return false
	}
	a.set(func() {
		a.note = &Note{Kind: "good", Text: fmt.Sprintf("%d configs taken in from configs.txt.", len(a.configs))}
	})
	return r.Error == "" || r.Count > 0
}

// HasConfigs says whether any config or subscription is stored.
func (a *App) HasConfigs() (yes bool) {
	a.store.read(func(d *data) { yes = len(d.Links) > 0 || len(d.Subs) > 0 })
	return
}

func (a *App) remove(gone func(*Config) bool) {
	keys := map[string]bool{}
	a.mu.Lock()
	for _, c := range a.configs {
		if gone(c) {
			keys[c.Key] = true
		}
	}
	a.mu.Unlock()
	drop := func(raw string) bool {
		l, err := ParseLink(raw)
		return err == nil && keys[l.Key()]
	}
	a.store.change(func(d *data) {
		d.Links = slices.DeleteFunc(d.Links, drop)
		for _, list := range d.SubLinks { // those come back with every refresh, so they are hidden
			for _, raw := range list {
				if drop(raw) && !slices.Contains(d.Hidden, raw) {
					d.Hidden = append(d.Hidden, raw)
				}
			}
		}
	})
	a.dropped(keys)
}

// removeSub takes out a subscription, and with it the configs that come from nowhere else.
func (a *App) removeSub(key string) {
	keys := map[string]bool{}
	a.mu.Lock()
	for _, c := range a.configs {
		keys[c.Key] = true
	}
	a.mu.Unlock()
	a.store.change(func(d *data) {
		for _, l := range d.SubLinks[key] {
			d.Hidden = slices.DeleteFunc(d.Hidden, func(h string) bool { return h == l })
		}
		d.Subs = slices.DeleteFunc(d.Subs, func(s string) bool { return s == key })
		delete(d.SubLinks, key)
		delete(d.SubNames, key)
		delete(d.Chosen, key)
	})
	a.dropped(keys)
}

// dropped renews the list after the person took something out of it and lets go of the configs in keys that are not there
// any more: the networks forget them, and a connection through one, or on its way to one, goes on with what is left. So does
// a search the connection waits for. Any other ends when it has nothing left to look at.
func (a *App) dropped(keys map[string]bool) {
	a.reload(context.Background(), noNames)
	a.mu.Lock()
	for _, c := range a.configs {
		delete(keys, c.Key)
	}
	n, _ := a.store.network(a.id.Key)
	renew := a.want && len(keys) > 0 && (a.phase == Connecting || a.now != nil && keys[a.now.Config] || keys[n.Pinned])
	lost := 0
	if a.find != nil {
		for _, c := range a.find.looks {
			if keys[c.Key] {
				lost++
			}
		}
		if lost < len(a.find.looks) && a.phase != Connecting {
			lost = 0
		}
	}
	a.mu.Unlock()
	fewer := false
	a.store.change(func(d *data) {
		d.Tunnels = slices.Clone(d.Tunnels)
		for i, t := range d.Tunnels {
			d.Tunnels[i].Configs = slices.DeleteFunc(slices.Clone(t.Configs), func(k string) bool { return keys[k] })
			fewer = fewer || len(d.Tunnels[i].Configs) < len(t.Configs)
		}
		for _, n := range d.Networks {
			n.Picks = slices.DeleteFunc(n.Picks, func(p Pick) bool { return keys[p.Config] })
			if keys[n.Pinned] {
				n.Pinned = ""
			}
		}
	})
	if lost > 0 {
		a.StopFind()
	}
	if renew {
		a.remake(func() {})
	} else if fewer { // a tunnel that uses one of them lets go of it
		a.nudge()
	}
}

// elsewhere lists the configs that are known to work on any network but this one.
func (s *Store) elsewhere(here string) map[string]bool {
	out := map[string]bool{}
	s.read(func(d *data) {
		for k, n := range d.Networks {
			for _, p := range n.Picks {
				if k != here {
					out[p.Config] = true
				}
			}
		}
	})
	return out
}

// subName is what the window calls a subscription: the name the person put behind its address with "#", as other apps do it,
// or its provider's name for it, or the site it is from.
func (d *data) subName(u string) string {
	addr, name, _ := strings.Cut(u, "#")
	if n, err := url.PathUnescape(name); err == nil {
		name = n
	}
	host := addr
	if p, err := url.Parse(addr); err == nil {
		host = p.Hostname()
	}
	return first(tidyTitle(name), d.SubNames[u], host)
}

var titleLine = regexp.MustCompile(`(?mi)^[ \t]*(?:#|//)[ \t]*profile-title:[ \t]*(.+)$`)

// title is a provider's name for its subscription. Panels send it as a header, plain or in Base64. A list that is only a file
// somewhere has it in a comment.
func title(header, body string) string {
	if m := titleLine.FindStringSubmatch(body); header == "" && m != nil {
		header = m[1]
	}
	if text, ok := strings.CutPrefix(strings.TrimSpace(header), "base64:"); ok {
		data, _ := decodeBase64(text)
		header = string(data)
	}
	return tidyTitle(header)
}

// tidyTitle makes a line of a name from outside, short enough to be one.
func tidyTitle(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, ""), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60])) + "…"
	}
	return s
}

// fetchSub loads a subscription and its name: through the running connection when there is one, else past the filter on the
// line.
func (a *App) fetchSub(ctx context.Context, u string) (out []string, name string, err error) {
	u, _, _ = strings.Cut(u, "#") // behind it is only a name, with whatever the person typed
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return nil, "", errors.New("the address is not valid")
	}
	if p.Scheme != "https" {
		return nil, "", errors.New("only https:// addresses are safe for this")
	}
	c, err := a.web(20 * time.Second)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", clientName)
	res, err := c.Do(req)
	if err != nil {
		return nil, "", errors.New("the server gave no answer")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, "", fmt.Errorf("the server answered %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, "", errors.New("the answer broke off")
	}
	text := plainText(string(body))
	links, _ := ParseLinks(text)
	if len(links) == 0 {
		return nil, "", errors.New("there are no configs in it")
	}
	for _, l := range links {
		out = append(out, l.Raw)
	}
	return out, title(res.Header.Get("Profile-Title"), text), nil
}

// web is a client for sites outside: through the running connection when there is one, else past the filter on the line.
func (a *App) web(limit time.Duration) (*http.Client, error) { return a.webBy(limit, false) }

// webBy keeps to the line when line says so.
func (a *App) webBy(limit time.Duration, line bool) (*http.Client, error) {
	a.mu.Lock()
	on, plain, port := a.phase == On, a.plain, a.port
	a.mu.Unlock()
	var c *http.Client
	switch {
	case on && !line:
		c = throughPort(port, limit)
	case plain != nil:
		c = httpClient(plain.Dial, true, limit)
	default:
		return nil, errors.New("there is no internet yet")
	}
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("the address leads away from https")
		}
		return nil
	}
	return c, nil
}

// refreshSubs reloads the subscriptions once a day, and those that never loaded every quarter of an hour. One whose name was
// never asked for comes from a version that did not know names, and is due as well.
func (a *App) refreshSubs() {
	a.mu.Lock()
	ready := a.online() && time.Since(a.subsTry) > 15*time.Minute
	a.mu.Unlock()
	if !ready {
		return
	}
	var due []string
	a.store.read(func(d *data) {
		for _, u := range d.Subs {
			if _, asked := d.SubNames[u]; !asked || len(d.SubLinks[u]) == 0 || time.Since(d.SubsAt) > 24*time.Hour {
				due = append(due, u)
			}
		}
	})
	if len(due) == 0 {
		return
	}
	a.set(func() { a.subsTry = time.Now() })
	go func() {
		some := false
		for _, u := range due {
			got, name, err := a.fetchSub(a.root, u)
			if some = some || err == nil; err == nil {
				a.store.change(func(d *data) {
					if slices.Contains(d.Subs, u) {
						d.SubLinks[u], d.SubNames[u] = got, name
					}
				})
			}
		}
		if some { // one that is gone for good must not have the others loaded again and again
			a.store.change(func(d *data) { d.SubsAt = time.Now() })
		}
		a.reload(a.root, allNames)
	}()
}

// Handler serves the state and the commands to the window. It refuses callers that are not the window itself.
func (a *App) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { answer(w, a.State()) })
	m.HandleFunc("POST /api/do", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Rah") != "1" { // a page elsewhere cannot send this header without being asked first
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		var q Ask
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&q) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		answer(w, a.Do(context.WithoutCancel(r.Context()), q))
	})
	return m
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
