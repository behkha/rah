package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	Checked time.Time `json:"checked"`
}

type data struct {
	Links      []string            `json:"links"`
	Subs       []string            `json:"subs,omitempty"`
	SubLinks   map[string][]string `json:"subLinks,omitempty"`
	SubsAt     time.Time           `json:"subsAt"`
	Networks   map[string]*Network `json:"networks"`
	LastKey    string              `json:"lastKey,omitempty"`
	Resolved   map[string]string   `json:"resolved,omitempty"` // server name -> last address that worked
	Browsers   bool                `json:"browsersOnly,omitempty"`
	IranDirect bool                `json:"iranDirect"`
	DNS        string              `json:"dns,omitempty"`  // "" automatic, "system", or addresses
	Stay       bool                `json:"stay,omitempty"` // do not change the config by itself
	WasOn      bool                `json:"wasOn,omitempty"`
	Port       int                 `json:"port,omitempty"` // the local port used last
}

// Store keeps the configs and what was learned, in one private file.
type Store struct {
	mu   sync.Mutex
	path string
	d    data
}

// OpenStore loads dir/state.json, or starts empty.
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "state.json"), d: data{IranDirect: true}}
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.d); err != nil {
			// A damaged file must not lock the person out: keep it aside and start clean.
			os.Rename(s.path, s.path+".damaged")
			s.d = data{IranDirect: true}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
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
	return s, nil
}

// change edits the data and writes it to disk.
func (s *Store) change(f func(*data)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.d)
	b, err := json.MarshalIndent(&s.d, "", " ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) read(f func(*data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.d)
}

// configs returns every usable link once: the ones added by hand, then those of the subscriptions.
func (s *Store) configs() []*Link {
	var raw []string
	s.read(func(d *data) {
		raw = append(raw, d.Links...)
		for _, u := range d.Subs {
			raw = append(raw, d.SubLinks[u]...)
		}
	})
	var out []*Link
	for _, r := range raw {
		if l, err := ParseLink(r); err == nil {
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
