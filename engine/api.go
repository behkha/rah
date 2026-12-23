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
	"slices"
	"strings"
	"time"
)

// View is everything the window shows.
type View struct {
	N        int        `json:"n"`
	Version  string     `json:"version"`
	Phase    string     `json:"phase"`
	Network  *NetView   `json:"network"`
	Now      *NowView   `json:"now"`
	Find     *Progress  `json:"find"`
	Note     *Note      `json:"note"`
	Configs  []ConfView `json:"configs"`
	Checked  *time.Time `json:"checked"`
	Pinned   bool       `json:"pinned"`
	Whole    bool       `json:"whole"`
	Iran     bool       `json:"iran"`
	Move     bool       `json:"move"`
	DNS      string     `json:"dns"`
	OwnDNS   []string   `json:"ownDns"` // the computer's own name servers
	Networks []NetView  `json:"networks"`
	Subs     []string   `json:"subs"`
	Other    string     `json:"other,omitempty"` // another VPN that is on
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
}

// State takes a snapshot for the window.
func (a *App) State() View {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := View{N: a.version, Version: Version, Phase: a.phase, Find: a.progress, Note: a.note, Configs: []ConfView{}, Networks: []NetView{}, Subs: []string{}, Other: a.other, OwnDNS: a.ownDNS}
	n, known := a.store.network(a.id.Key)
	if a.id.Key != "" {
		v.Network = &NetView{Key: a.id.Key, Name: first(n.Name, a.id.Name), Color: first(n.Color, a.id.Color), Place: n.Place,
			Kind: a.line.Kind, Known: known && len(n.Picks) > 0}
	}
	a.store.read(func(d *data) {
		v.Whole, v.Iran, v.Move, v.DNS = !d.Browsers, d.IranDirect, !d.Stay, d.DNS
		v.Subs = append(v.Subs, d.Subs...)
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
	seen := map[string]bool{}
	setups := map[string]string{}
	for _, p := range slices.Backward(n.Picks) {
		setups[p.Config] = p.Setup.Words()
	}
	row := func(c *Config, state string, m Measure) {
		if seen[c.Key] {
			return
		}
		seen[c.Key] = true
		v.Configs = append(v.Configs, ConfView{Key: c.Key, Name: c.Name, State: state, Down: m.Down, Up: m.Up, Open: m.Open,
			Drops:   m.Fails > 0 || m.Stall > 0,
			Current: a.now != nil && a.phase == On && a.now.Config == c.Key, Pinned: n.Pinned == c.Key, Setup: setups[c.Key]})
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
	for _, c := range a.configs {
		if !slices.Contains(n.Dead, c.Key) {
			row(c, "new", Measure{})
		}
	}
	for _, c := range a.configs {
		row(c, "silent", Measure{})
	}
	return v
}

// Ask is one command from the window.
type Ask struct {
	Do    string `json:"do"`
	Text  string `json:"text"`
	Key   string `json:"key"`
	On    bool   `json:"on"`
	Name  string `json:"name"`
	Place string `json:"place"`
	Color string `json:"color"`
}

// Answer is what a command gives back.
type Answer struct {
	Error string    `json:"error,omitempty"`
	Text  string    `json:"text,omitempty"`
	Count int       `json:"count"`
	Known int       `json:"known"`
	Subs  int       `json:"subs"`
	Bad   []BadLine `json:"bad,omitempty"`
	// Fragment is what to set in another app when the route needs a split hello, which a link cannot carry.
	Fragment string `json:"fragment,omitempty"`
	Mux      int    `json:"mux,omitempty"`
}

// Do carries out a command. Slow ones go on in the background; their progress shows in the state.
func (a *App) Do(ctx context.Context, q Ask) (r Answer) {
	fail := func(err error) Answer { return Answer{Error: capital(err.Error()) + "."} }
	a.mu.Lock()
	here := a.id.Key
	a.mu.Unlock()
	switch q.Do {
	case "connect":
		a.Connect()
	case "disconnect":
		a.Disconnect()
	case "find":
		a.Find()
	case "stopfind":
		a.StopFind()
	case "dismiss":
		a.set(func() { a.note = nil })
	case "check":
		return a.check(q.Text)
	case "add":
		return a.add(ctx, q.Text)
	case "remove":
		a.remove(func(c *Config) bool { return c.Key == q.Key })
	case "removesilent":
		n, _ := a.store.network(here)
		a.remove(func(c *Config) bool { return slices.Contains(n.Dead, c.Key) })
	case "use", "best":
		a.store.change(func(d *data) {
			if n := d.Networks[here]; n != nil {
				n.Pinned = q.Key
			}
		})
		a.set(func() { a.note = nil; a.now = a.standing() })
		a.Connect()
	case "whole":
		a.store.change(func(d *data) { d.Browsers = !q.On })
		a.reframe()
	case "iran":
		a.store.change(func(d *data) { d.IranDirect = q.On })
		a.reframe()
	case "move":
		a.store.change(func(d *data) { d.Stay = !q.On })
		a.set(func() {})
	case "dns":
		said, err := a.tryDNS(ctx, q.Text)
		if err != nil {
			return fail(err)
		}
		a.store.change(func(d *data) { d.DNS = strings.TrimSpace(q.Text) })
		a.reframe()
		return Answer{Text: said}
	case "network":
		a.store.change(func(d *data) {
			if n := d.Networks[q.Key]; n != nil {
				n.Name, n.Place, n.Color = first(strings.TrimSpace(q.Name), n.Name), strings.TrimSpace(q.Place), first(q.Color, n.Color)
			}
		})
		a.set(func() {})
	case "forget":
		a.store.change(func(d *data) { delete(d.Networks, q.Key) })
		a.set(func() { a.now = a.standing() })
	case "removesub":
		a.store.change(func(d *data) {
			d.Subs = slices.DeleteFunc(d.Subs, func(s string) bool { return s == q.Key })
			delete(d.SubLinks, q.Key)
		})
		a.reload(ctx)
	case "phone":
		return a.forPhone(ctx, q.Key)
	default:
		return fail(errors.New("unknown command"))
	}
	return
}

// reframe restarts a running connection after a setting that a change of route cannot carry over.
func (a *App) reframe() {
	a.set(func() { a.note = nil })
	if !a.wanted() {
		return
	}
	go func() {
		a.op.Lock()
		a.takeDown()
		a.op.Unlock()
		a.connect()
	}()
}

func (a *App) forPhone(ctx context.Context, key string) Answer {
	a.mu.Lock()
	c := a.config(key)
	n, _ := a.store.network(a.id.Key)
	a.mu.Unlock()
	if c == nil {
		return Answer{Error: "This config is gone."}
	}
	p := Pick{Config: key}
	for _, x := range n.Picks {
		if x.Config == key {
			p = x
			break
		}
	}
	r, _ := a.route(ctx, p)
	out := Answer{Text: r.ForOtherApps(c.Name), Mux: r.Setup.Mux}
	if f := r.Setup.fragment(); f != nil {
		out.Fragment = fmt.Sprintf("%v, length %v, interval %v", f["packets"], f["length"], f["delay"])
	}
	return out
}

// ---- adding and removing configs ----

func splitSubs(text string) (subs []string, rest string) {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "https://") || strings.HasPrefix(t, "http://") {
			subs = append(subs, t)
		} else {
			keep = append(keep, l)
		}
	}
	return subs, strings.Join(keep, "\n")
}

// check looks at pasted text without storing it.
func (a *App) check(text string) (r Answer) {
	subs, rest := splitSubs(text)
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
	r.Count, r.Subs, r.Bad = len(links)-r.Known, len(subs), bad
	return
}

func (a *App) add(ctx context.Context, text string) (r Answer) {
	r = a.check(text)
	subs, rest := splitSubs(text)
	links, _ := ParseLinks(rest)
	for _, u := range subs {
		got, err := a.fetchSub(ctx, u)
		if err != nil {
			return Answer{Error: "The subscription did not load: " + err.Error() + "."}
		}
		r.Count += len(got)
		a.store.change(func(d *data) {
			if !slices.Contains(d.Subs, u) {
				d.Subs = append(d.Subs, u)
			}
			d.SubLinks[u], d.SubsAt = got, time.Now()
		})
	}
	a.store.change(func(d *data) {
		for _, l := range links {
			if !slices.Contains(d.Links, l.Raw) {
				d.Links = append(d.Links, l.Raw)
			}
		}
	})
	a.reload(ctx)
	return
}

// Import adds configs from a text, for the file that comes with the installer. It returns how many were new.
func (a *App) Import(ctx context.Context, text string) int { return a.add(ctx, text).Count }

func (a *App) remove(gone func(*Config) bool) {
	keys := map[string]bool{}
	for _, c := range a.configsNow() {
		if gone(c) {
			keys[c.Key] = true
		}
	}
	drop := func(raw string) bool {
		l, err := ParseLink(raw)
		return err == nil && (keys[l.Key(true)] || keys[l.Key(false)])
	}
	a.store.change(func(d *data) {
		d.Links = slices.DeleteFunc(d.Links, drop)
		for u := range d.SubLinks {
			d.SubLinks[u] = slices.DeleteFunc(d.SubLinks[u], drop)
		}
		for _, n := range d.Networks {
			n.Picks = slices.DeleteFunc(n.Picks, func(p Pick) bool { return keys[p.Config] })
			if keys[n.Pinned] {
				n.Pinned = ""
			}
		}
	})
	a.reload(context.Background())
}

// fetchSub loads a subscription: through the running connection when there is one, else past the filter on the line.
func (a *App) fetchSub(ctx context.Context, u string) ([]string, error) {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return nil, errors.New("the address is not valid")
	}
	a.mu.Lock()
	on, plain := a.phase == On, a.plain
	a.mu.Unlock()
	var c *http.Client
	switch {
	case on:
		proxy := &url.URL{Scheme: "socks5", Host: fmt.Sprintf("127.0.0.1:%d", a.spec.Port)}
		c = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	case plain != nil:
		c = httpClient(plain.Dial, true, 20*time.Second)
	default:
		return nil, errors.New("there is no internet")
	}
	c.CheckRedirect = nil
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", clientName)
	res, err := c.Do(req)
	if err != nil {
		return nil, errors.New("the server gave no answer")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("the server answered %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, errors.New("the answer broke off")
	}
	links, _ := ParseLinks(string(body))
	if len(links) == 0 {
		return nil, errors.New("there are no configs in it")
	}
	var out []string
	for _, l := range links {
		out = append(out, l.Raw)
	}
	return out, nil
}

// refreshSubs reloads the subscriptions once a day while connected.
func (a *App) refreshSubs(ctx context.Context) {
	var subs []string
	a.store.read(func(d *data) {
		if time.Since(d.SubsAt) > 24*time.Hour {
			subs = append(subs, d.Subs...)
		}
	})
	if len(subs) == 0 {
		return
	}
	a.store.change(func(d *data) { d.SubsAt = time.Now() })
	for _, u := range subs {
		if got, err := a.fetchSub(ctx, u); err == nil {
			a.store.change(func(d *data) {
				if slices.Contains(d.Subs, u) {
					d.SubLinks[u] = got
				}
			})
		}
	}
	a.reload(ctx)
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
