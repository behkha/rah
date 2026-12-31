package engine

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Pick is one tested route on one network.
type Pick struct {
	Config string    `json:"config"` // Link.Key
	Name   string    `json:"name"`
	Addr   string    `json:"addr"`
	Setup  Setup     `json:"setup"`
	M      Measure   `json:"m"`
	When   time.Time `json:"when"`
}

// Network is what the app remembers about one operator.
type Network struct {
	Key     string    `json:"key"`
	Name    string    `json:"name"`
	Color   string    `json:"color"`
	Place   string    `json:"place,omitempty"` // the person's own word for it: "Home"
	Picks   []Pick    `json:"picks"`           // best first, one per config, then spare addresses of the winner
	Dead    []string  `json:"dead,omitempty"`  // configs that did not answer in the last full search
	Pinned  string    `json:"pinned,omitempty"`
	All     bool      `json:"all,omitempty"` // searches look at every config here: none of the chosen ones got through
	Checked time.Time `json:"checked"`
}

type data struct {
	Links      []string            `json:"links"`
	Subs       []string            `json:"subs,omitempty"`
	SubLinks   map[string][]string `json:"subLinks,omitempty"`
	SubNames   map[string]string   `json:"subNames,omitempty"` // what their providers call them
	SubsAt     time.Time           `json:"subsAt"`
	Hidden     []string            `json:"hidden,omitempty"` // subscription links the person removed
	Chosen     map[string][]string `json:"chosen,omitempty"` // which configs searches look at, see Choose
	Networks   map[string]*Network `json:"networks"`
	LastKey    string              `json:"lastKey,omitempty"`
	Release    *Release            `json:"release,omitempty"`  // a newer version of the app that is out
	Looked     time.Time           `json:"looked"`             // when it last knew which version is the newest
	NoLook     bool                `json:"noLook,omitempty"`   // it does not look for one by itself
	Resolved   map[string]string   `json:"resolved,omitempty"` // server name -> last address that worked
	Browsers   bool                `json:"browsersOnly,omitempty"`
	Proxy      bool                `json:"proxyOnly,omitempty"` // with browsersOnly: not even those, see mode
	Door       *Door               `json:"proxy,omitempty"`
	IranDirect bool                `json:"iranDirect"`
	Rules      []Rule              `json:"rules,omitempty"`      // apps, sites and addresses with a way of their own
	RestDirect bool                `json:"restDirect,omitempty"` // everything else skips the tunnel
	Tunnels    []Extra             `json:"tunnels,omitempty"`    // beside the main one
	Lend       bool                `json:"lend,omitempty"`       // one without a way through uses the main one
	DNS        string              `json:"dns,omitempty"`        // "" automatic, "system", or addresses
	Sites      []string            `json:"sites"`                // whose view of this computer the person checks, null until they change the list
	Stay       bool                `json:"stay,omitempty"`       // do not change the config by itself
	WasOn      bool                `json:"wasOn,omitempty"`
	Port       int                 `json:"port,omitempty"` // the local port used last
}

// Store keeps the configs and what was learned, in one private file.
type Store struct {
	mu   sync.Mutex
	path string
	last string // what the file holds
	d    data
}

// OpenStore loads dir/state.json, or starts empty.
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "state.json"), d: data{IranDirect: true}}
	for _, p := range []string{s.path, s.path + ".bak"} { // the copy before the last, should a power cut have spoilt the file
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		d := data{IranDirect: true}
		if err == nil && json.Unmarshal(b, &d) == nil {
			s.d = d
			break
		} else if err == nil && p == s.path {
			os.Rename(p, p+".damaged")
		}
	}
	if s.d.Networks == nil {
		s.d.Networks = map[string]*Network{}
	}
	if s.d.Resolved == nil {
		s.d.Resolved = map[string]string{}
	}
	if s.d.SubLinks == nil {
		s.d.SubLinks = map[string][]string{}
	}
	if s.d.SubNames == nil {
		s.d.SubNames = map[string]string{}
	}
	return s, nil
}

// change edits the data and writes it to disk, so that at every moment one complete file exists.
func (s *Store) change(f func(*data)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.d)
	b, err := json.MarshalIndent(&s.d, "", " ")
	if err != nil || string(b) == s.last {
		return err
	}
	tmp := s.path + ".tmp"
	w, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	if e := w.Sync(); err == nil {
		err = e
	}
	if e := w.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	os.Remove(s.path + ".bak")
	os.Rename(s.path, s.path+".bak")
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.last = string(b)
	return nil
}

func (s *Store) port() (p int) { s.read(func(d *data) { p = d.Port }); return }

func (s *Store) resolved() map[string]string {
	out := map[string]string{}
	s.read(func(d *data) { maps.Copy(out, d.Resolved) })
	return out
}

// nameless is where Rah on Windows kept all Iranian operators together up to 1.5.0, see operators. The first one that is known by name takes
// over what is there.
const nameless = "as0"

// network returns what is kept about an operator, making room for a new one.
func (d *data) network(id Identity) *Network {
	n := d.Networks[id.Key]
	if n == nil {
		n = &Network{Key: id.Key, Name: id.Name, Color: id.Color}
		if one := d.Networks[nameless]; one != nil && id.iranian() {
			n.Picks, n.Pinned, n.Place = one.Picks, one.Pinned, one.Place // good enough to connect with. As Checked is empty, a search follows
			if one.Name != unnamedOperator {                              // the person has typed one
				n.Name, n.Color = one.Name, one.Color
			}
		}
		d.Networks[id.Key] = n
	}
	if id.iranian() {
		delete(d.Networks, nameless)
	}
	d.LastKey = id.Key
	return n
}

func (s *Store) read(f func(*data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.d)
}

// configs returns every usable link once: the ones added by hand, then those of the subscriptions.
func (s *Store) configs() []*Link {
	type listed struct{ raw, sub string }
	var all []listed
	s.read(func(d *data) {
		for _, l := range d.Links {
			all = append(all, listed{raw: l})
		}
		for _, u := range d.Subs {
			for _, l := range d.SubLinks[u] {
				if !slices.Contains(d.Hidden, l) {
					all = append(all, listed{l, u})
				}
			}
		}
	})
	var out []*Link
	for _, x := range all {
		if l, err := ParseLink(x.raw); err == nil {
			l.Sub = x.sub
			out = append(out, l)
		}
	}
	return out
}

func (s *Store) network(key string) (n Network, ok bool) {
	s.read(func(d *data) {
		if p := d.Networks[key]; p != nil {
			n, ok = *p, true
			n.Picks = append([]Pick(nil), p.Picks...)
			n.Dead = append([]string(nil), p.Dead...)
		}
	})
	return
}
