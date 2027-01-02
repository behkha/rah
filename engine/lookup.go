package engine

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	mrand "math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
)

// On a day when nothing else leaves the country, its name servers still pass questions on, also for names nobody has heard of. So a config
// can travel inside them: every question carries a piece of the connection in its name, and every answer brings up to 900 bytes back as
// text. The core calls it "xdns", and its server is at the other end, as the name server in charge of that zone.
//
// Its client is not used. After a few lost answers it falls silent for up to ten seconds, most of its thousand questions a second carry
// nothing, and it keeps one port per name server, while lines let some ports through and silently drop others.

// lookupMark among an outbound's socket settings asks for this way, like echoMark for pings. The address dialled is the zone.
const lookupMark = 0x52616822

// lookupServers are name servers that pass such questions on, with how many a second they get at first and at most. Cloudflare takes 800
// without losing one. Google goes silent for a quarter of an hour once it has had enough, for all names in the zone's domain.
var lookupServers = []struct {
	addr        string
	first, most float64
}{{"1.1.1.1", 250, 1000}, {"1.0.0.1", 250, 1000}, {"8.8.8.8", 100, 150}, {"8.8.4.4", 100, 150}, {"4.2.2.4", 50, 100}, {"9.9.9.9", 50, 150},
	{"208.67.222.222", 50, 150}, {"178.22.122.100", 30, 200}, {"185.51.200.2", 30, 200}, {"217.218.155.155", 30, 200},
	{"217.218.127.127", 30, 200}, {"5.202.100.100", 30, 200}}

const (
	lookupPorts    = 6                       // source ports per name server
	lookupLost     = 1300 * time.Millisecond // the far end keeps a question up to a second when it has nothing to say
	lookupQuiet    = time.Second             // after this long without traffic questions become rare
	lookupFew      = 4                       // under way while there is traffic, so that an answer never has to wait for a question
	lookupMany     = 260                     // and at most
	lookupHead     = 12                      // who asks, what kind, and something random: no question may ever be asked twice
	lookupKindData = 3
	lookupKindAsk  = 8
	lookupIsText   = 2                     // what the far end calls a TXT question
	lookupNear     = 70 * time.Millisecond // no answer comes back from abroad sooner
)

// Large and small letters are the same to name servers, and some mix them on purpose. So do we: a line was seen to swallow every long
// question with "v2ra" in it, in small letters. One piece in 4,500 had it by chance, came again with the same letters, and the connection
// waited for it for ever. Mixed anew each time, no piece can be stuck.
var lookupLetters = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var (
	lookupWaysMu sync.Mutex
	lookupWays   = map[string]*lookupWay{}
)

// dialLookups gives the core a way to the far end inside questions for names in zone.
func dialLookups(zone, iface string) (net.Conn, error) {
	lookupWaysMu.Lock()
	defer lookupWaysMu.Unlock()
	key := zone + "|" + iface
	a := lookupWays[key]
	if a == nil {
		var err error
		if a, err = newLookupWay(zone, iface); err != nil {
			return nil, err
		}
		lookupWays[key] = a
		go a.run(key)
	}
	t := &talk{a: a, in: make(chan []byte, 1024), done: make(chan struct{}), stands: map[uint64]bool{}, went: map[uint64]time.Time{}}
	rand.Read(t.me[:])
	t.me[0] = t.me[0]&^3 | lookupIsText
	a.mu.Lock()
	a.talks = append(a.talks, t)
	a.used = time.Now()
	a.mu.Unlock()
	return &xnet.PacketConnWrapper{PacketConn: t, Dest: lookupAddr}, nil
}

var lookupAddr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53} // nobody looks at it

// lookupWay asks the name servers over one network card, for all connections to one zone.
type lookupWay struct {
	mu      sync.Mutex
	line    Line
	zone    []byte // as it stands in a question
	room    int
	servers []*lookupServer
	talks   []*talk
	turn    int
	used    time.Time
	looked  time.Time
}

// lookupServer is one name server.
type lookupServer struct {
	addr        string
	most, rate  float64 // questions a second
	have        float64 // that may go now
	filled      time.Time
	ports       []*lookupPort
	next        int
	heard, lost int  // in this second
	under       int  // questions under way, but for trials
	dry         bool // it could have been given more
	took        time.Duration
	miss        float64   // share of questions without an answer, over the last seconds
	gone        time.Time // since when not one port has answered
	silent      int       // how often it has come to that in a row
	rest        time.Time // left alone until then
}

// lookupPort is one source port to a name server.
type lookupPort struct {
	w     *lookupServer
	c     net.Conn
	open  map[uint16]lookupAsked
	born  time.Time
	alive bool // it gives answers
	last  time.Time
	tries int // questions since the last one
}

type lookupAsked struct {
	at    time.Time
	t     *talk
	trial bool // only to see whether the port is alive
}

// miss gives up on a question.
func (p *lookupPort) miss(id uint16, q lookupAsked) {
	delete(p.open, id)
	if !q.trial {
		p.w.lost++
		p.w.under--
		q.t.out--
	}
}

// answers says whether one of its ports does.
func (w *lookupServer) answers() bool {
	return slices.ContainsFunc(w.ports, func(p *lookupPort) bool { return p.alive })
}

// cost is how long a piece takes this way, with the chance that it has to go again.
func (w *lookupServer) cost() time.Duration {
	return w.took + time.Duration(w.miss*float64(time.Second))
}

func newLookupWay(zone, iface string) (*lookupWay, error) {
	a := &lookupWay{line: Line{Iface: iface}}
	if iface != "" {
		ifi, err := net.InterfaceByName(iface)
		if err != nil {
			return nil, err
		}
		a.line.Index = ifi.Index
	}
	for _, l := range strings.Split(strings.Trim(strings.ToLower(zone), "."), ".") {
		if len(l) == 0 || len(l) > 63 {
			return nil, errors.New("this is not a zone")
		}
		a.zone = append(append(a.zone, byte(len(l))), l...)
	}
	a.zone = append(a.zone, 0)
	if a.room = lookupRoom(zone); a.room < 60 {
		return nil, errors.New("the zone's name is too long")
	}
	now := time.Now()
	add := func(addr string, first, most float64) {
		a.servers = append(a.servers, &lookupServer{addr: addr, rate: first, most: most, filled: now, took: 400 * time.Millisecond})
	}
	for _, s := range lookupServers {
		add(s.addr, s.first, s.most)
	}
	for _, own := range ownNameServers(a.line) { // the operator's own are the last to be cut off
		if !slices.ContainsFunc(a.servers, func(w *lookupServer) bool { return w.addr == own }) {
			add(own, 30, 200)
		}
	}
	a.looked = now
	return a, nil
}

// dial opens another source port to a name server. Windows would send from the address of the virtual card, and no answer finds that.
func (a *lookupWay) dial(addr string) (net.Conn, error) {
	d := net.Dialer{Control: bindTo(a.line.Index)}
	if ifi, err := net.InterfaceByIndex(a.line.Index); err == nil {
		if ip := net.ParseIP(addrOn(ifi)); ip != nil {
			d.LocalAddr = &net.UDPAddr{IP: ip}
		}
	}
	return d.Dial("udp4", net.JoinHostPort(addr, "53"))
}

// lookupRoom is how many bytes of the connection fit into one question. A name has 255 at most, in parts of 63.
func lookupRoom(zone string) int {
	left := 255 - len(strings.Trim(zone, ".")) - 2
	n := 0
	for {
		c := lookupLetters.EncodedLen(n + 1)
		if c+(c+62)/63 > left {
			return n - lookupHead
		}
		n++
	}
}

// question writes one down: number, head, the contents as a name, the zone, and that the answer may have 1232 bytes.
func (a *lookupWay) question(b []byte, id uint16, data []byte) []byte {
	b = binary.BigEndian.AppendUint16(b, id)
	b = append(b, 1, 0, 0, 1, 0, 0, 0, 0, 0, 1)
	var room [256]byte
	text := room[:lookupLetters.EncodedLen(len(data))]
	lookupLetters.Encode(text, data)
	var mix uint64
	for i, c := range text {
		if i%64 == 0 {
			mix = mrand.Uint64()
		}
		if c >= 'a' && mix&1 == 1 {
			text[i] = c - 'a' + 'A'
		}
		mix >>= 1
	}
	for len(text) > 0 {
		n := min(63, len(text))
		b = append(append(b, byte(n)), text[:n]...)
		text = text[n:]
	}
	b = append(b, a.zone...)
	return append(b, 0, 16, 0, 1 /* what follows is the size */, 0, 0, 41, 1232>>8, 1232&255, 0, 0, 0, 0, 0, 0)
}

// lookupParts takes the pieces out of an answer. An answer of the far end has one record of text, if only an empty one, which Cloudflare
// leaves out. ok is false when somebody else speaks: the name server refuses, it failed, it says at once that there is nothing, or a
// filter gives an address.
func lookupParts(b []byte, took time.Duration) (parts [][]byte, ok bool) {
	if len(b) < 12 || b[2]&0x80 == 0 || b[2]&2 != 0 || b[3]&15 != 0 {
		return nil, false
	}
	questions, answers := int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
	if answers == 0 {
		return nil, took >= lookupNear
	}
	at := 12
	name := func() bool {
		for at < len(b) {
			switch n := int(b[at]); {
			case n == 0:
				at++
				return true
			case n >= 0xC0:
				at += 2
				return at <= len(b)
			default:
				at += 1 + n
			}
		}
		return false
	}
	for range questions {
		if !name() {
			return nil, false
		}
		at += 4
	}
	var text []byte
	said := false
	for range answers {
		if !name() || at+10 > len(b) {
			return nil, false
		}
		kind, n := binary.BigEndian.Uint16(b[at:]), int(binary.BigEndian.Uint16(b[at+8:]))
		at += 10
		if at+n > len(b) {
			return nil, false
		}
		if kind == 16 && !said {
			said = true
			for r := b[at : at+n]; len(r) > 0; {
				k := min(int(r[0]), len(r)-1)
				text = append(text, r[1:1+k]...)
				r = r[1+k:]
			}
		}
		at += n
	}
	if !said {
		return nil, false
	}
	for len(text) >= 2 {
		n, last := int(text[0]&0x3F)<<8|int(text[1]), text[0]&0xC0 == 0xC0
		if text = text[2:]; n > len(text) {
			return nil, true
		}
		parts = append(parts, text[:n:n])
		if text = text[n:]; last {
			break
		}
	}
	return parts, true
}

// run keeps the questions going until nobody has needed them for a while.
func (a *lookupWay) run(key string) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	slow := false
	for now := range tick.C {
		a.mu.Lock()
		a.look(now)
		a.push(now)
		quiet := now.Sub(a.used) > 2*time.Second
		over := len(a.talks) == 0 && now.Sub(a.used) > 20*time.Second
		a.mu.Unlock()
		if quiet != slow {
			slow = quiet
			tick.Reset(map[bool]time.Duration{true: 50 * time.Millisecond, false: 5 * time.Millisecond}[slow])
		}
		if !over {
			continue
		}
		lookupWaysMu.Lock()
		a.mu.Lock()
		if over = len(a.talks) == 0; over {
			delete(lookupWays, key)
			for _, w := range a.servers {
				for _, p := range w.ports {
					p.c.Close()
				}
			}
		}
		a.mu.Unlock()
		lookupWaysMu.Unlock()
		if over {
			return
		}
	}
}

// look gives up on questions without an answer, replaces dead ports, and decides what every name server gets next.
func (a *lookupWay) look(now time.Time) {
	if len(a.talks) == 0 {
		return
	}
	for _, w := range a.servers {
		for i := 0; i < len(w.ports); i++ {
			p := w.ports[i]
			for id, q := range p.open {
				if now.Sub(q.at) > lookupLost {
					p.miss(id, q)
				}
			}
			if p.alive && p.tries >= 12 && now.Sub(p.last) > lookupLost { // it has died since
				p.alive = false
			}
			if !p.alive && len(p.open) == 0 && now.Sub(p.born) > lookupLost { // also one that is refused at once has to last a moment
				p.c.Close()
				w.ports = slices.Delete(w.ports, i, i+1)
				i--
			}
		}
		for len(w.ports) < lookupPorts && !now.Before(w.rest) {
			c, err := a.dial(w.addr)
			if err != nil {
				w.rest = now.Add(5 * time.Second)
				break
			}
			if u, ok := c.(*net.UDPConn); ok {
				u.SetReadBuffer(1 << 20)
			}
			p := &lookupPort{w: w, c: c, open: map[uint16]lookupAsked{}, born: now}
			w.ports = append(w.ports, p)
			go a.listen(p)
		}
	}
	if now.Sub(a.looked) < time.Second {
		return
	}
	a.looked = now
	for _, w := range a.servers {
		n := w.heard + w.lost
		if n < 6 { // one that did badly, perhaps in a jam of our own, gets another chance: a few trials show how quick it is now
			w.miss *= .8
			for i := 0; i < 3 && now.Sub(a.used) < 2*time.Second && !now.Before(w.rest); i++ {
				if p := w.port(); p != nil {
					a.ask(p, a.talks[0], nil, now, true)
				}
			}
		}
		if n >= 6 {
			share := float64(w.lost) / float64(n)
			w.miss = (w.miss + share) / 2
			if share > .3 {
				w.rate = max(10, w.rate*.7)
			} else if share < .12 && w.dry {
				w.rate = min(w.most, w.rate*1.4)
			}
		}
		switch {
		case w.answers():
			w.silent, w.gone = 0, time.Time{}
		case now.Before(w.rest):
		case w.gone.IsZero():
			w.gone = now
		case now.Sub(w.gone) > 3*time.Second: // it is tried again later, and less and less often
			w.silent = min(w.silent+1, 5)
			w.rest, w.gone = now.Add(time.Duration(2<<w.silent)*time.Second), time.Time{}
			for _, p := range w.ports {
				for id, q := range p.open {
					p.miss(id, q)
				}
				p.c.Close()
			}
			w.ports = nil
		}
		w.heard, w.lost, w.dry = 0, 0, false
	}
	if !slices.ContainsFunc(a.servers, (*lookupServer).answers) { // the line itself is away, or has just come back
		for _, w := range a.servers {
			if soon := now.Add(4 * time.Second); w.rest.After(soon) {
				w.rest = soon
			}
		}
	}
	for _, t := range a.talks {
		for k, at := range t.went {
			if now.Sub(at) > 3*time.Second {
				delete(t.went, k)
			}
		}
	}
}

// push sends what may go: pieces of the connections first, then the questions that give the far end room to answer.
func (a *lookupWay) push(now time.Time) {
	for _, w := range a.servers {
		w.have = min(max(2, w.rate*.04), w.have+w.rate*now.Sub(w.filled).Seconds())
		w.filled = now
		for _, p := range w.ports { // a port has to show that it is alive before anything depends on it
			if !p.alive && p.tries < 2 && len(a.talks) > 0 && now.Sub(p.born) >= time.Duration(p.tries)*150*time.Millisecond && !now.Before(w.rest) {
				a.ask(p, a.talks[0], nil, now, true)
			}
		}
	}
	for idle := 0; idle < len(a.talks); {
		a.turn++
		t := a.talks[a.turn%len(a.talks)]
		if len(t.first)+len(t.queue) == 0 && t.out >= t.wants(now) {
			idle++
			continue
		}
		p := a.port(now)
		if p == nil {
			return
		}
		idle = 0
		if len(t.first) > 0 {
			a.ask(p, t, t.first[0], now, false)
			t.first = t.first[1:]
			continue
		}
		if len(t.queue) == 0 {
			a.ask(p, t, nil, now, false)
			continue
		}
		piece := t.queue[0]
		t.queue = t.queue[1:]
		if k, ok := pieceOf(piece); ok {
			delete(t.stands, k)
			t.went[k] = now
		}
		a.ask(p, t, piece, now, false)
	}
}

// port picks where the next question goes: the quickest name server that may have another one, on the next of its living ports.
func (a *lookupWay) port(now time.Time) *lookupPort {
	var best *lookupServer
	quickest := time.Duration(1 << 62)
	for _, w := range a.servers {
		if !now.Before(w.rest) && w.answers() {
			quickest = min(quickest, w.cost())
		}
	}
	for _, w := range a.servers {
		// Much slower ones would put the pieces out of order, and the core then sends many of them twice.
		if now.Before(w.rest) || w.cost() > quickest*5/2 || !w.answers() {
			continue
		}
		if w.have < 1 || w.under >= max(8, int(w.rate*.35)) { // more would only stand in line somewhere on the way, and get lost there
			w.dry = true
		} else if best == nil || w.cost() < best.cost() {
			best = w
		}
	}
	if best == nil {
		return nil
	}
	return best.port()
}

// port is the next of its living ports, nil when there is none.
func (w *lookupServer) port() *lookupPort {
	for range w.ports {
		w.next++
		if p := w.ports[w.next%len(w.ports)]; p.alive {
			return p
		}
	}
	return nil
}

func (a *lookupWay) ask(p *lookupPort, t *talk, piece []byte, now time.Time, trial bool) {
	var data [lookupHead + 255]byte
	copy(data[:], t.me[:])
	n := lookupHead + len(piece)
	if data[8] = lookupKindData; len(piece) == 0 {
		data[8], n = lookupKindAsk, 17
		rand.Read(data[9:17])
	} else {
		rand.Read(data[9:12])
		copy(data[lookupHead:], piece)
	}
	var id [2]byte
	for range 8 {
		rand.Read(id[:])
		if _, taken := p.open[binary.BigEndian.Uint16(id[:])]; !taken {
			break
		}
	}
	var room [512]byte
	p.open[binary.BigEndian.Uint16(id[:])] = lookupAsked{now, t, trial}
	p.tries++
	if !trial {
		p.w.have--
		p.w.under++
		t.out++
	}
	p.c.Write(a.question(room[:0], binary.BigEndian.Uint16(id[:]), data[:n])) // an error is about this one alone. It counts as lost on the way
}

func (a *lookupWay) listen(p *lookupPort) {
	b := make([]byte, 4096)
	for {
		n, err := p.c.Read(b)
		if errors.Is(err, net.ErrClosed) {
			return
		} else if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if n >= 12 {
			a.hear(p, b[:n])
		}
	}
}

func (a *lookupWay) hear(p *lookupPort, b []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := binary.BigEndian.Uint16(b)
	q, ok := p.open[id]
	if !ok {
		return
	}
	delete(p.open, id)
	now, t, w := time.Now(), q.t, p.w
	parts, ok := lookupParts(b, now.Sub(q.at))
	if !q.trial {
		t.out--
		w.under--
		if ok {
			w.heard++
		} else {
			w.lost++
		}
	}
	if !ok {
		return
	}
	p.alive, p.last, p.tries = true, now, 0
	if took := now.Sub(q.at); took < w.took {
		w.took -= (w.took - took) / 4
	} else if len(parts) > 0 { // an empty one may have been kept waiting at the far end
		w.took += (took - w.took) / 32
	}
	if len(parts) == 0 {
		t.want = max(0, t.want-2)
	} else {
		t.want = min(lookupMany, max(t.want, lookupFew)+1)
		t.stir(now)
		for _, x := range parts {
			t.give(slices.Clone(x))
			if end := t.forgotten(x, now); end != nil {
				t.give(end)
			}
		}
	}
	a.push(now)
}

// talk is one connection of the core: packets in, packets out.
type talk struct {
	a      *lookupWay
	me     [8]byte              // the far end knows its clients by it, for they all come from the name servers' addresses
	first  [][]byte             // what says which pieces have come, and that this side is still there
	queue  [][]byte             // pieces of the connection
	stands map[uint64]bool      // pieces in the queue
	went   map[uint64]time.Time // pieces on their way
	in     chan []byte
	want   float64 // questions it would like to have under way
	out    int     // and has
	active time.Time
	next   time.Time
	gap    time.Duration
	begun  bool      // the far end has had the first piece
	lost   time.Time // since when it expects it again
	done   chan struct{}
	once   sync.Once
}

func (t *talk) give(p []byte) {
	select {
	case t.in <- p:
	default: // nobody reads any more, or not fast enough. The core asks for it again
	}
}

// forgotten notices that the far end knows nothing of this connection any more, after a restart for example, and returns the packet that
// ends it. The far end then takes every later piece for the middle of a new connection: it confirms them all and waits for the first one
// for ever, and the core would wait with it. What gives it away is that it suddenly expects that first piece again.
func (t *talk) forgotten(p []byte, now time.Time) []byte {
	if len(p) < 16 || p[2] != 0 && p[2] != 3 {
		return nil
	}
	if next := binary.BigEndian.Uint32(p[8:]); next > 0 {
		t.begun, t.lost = true, time.Time{}
	} else if !t.begun {
	} else if t.lost.IsZero() {
		t.lost = now
	} else if now.Sub(t.lost) > 2*time.Second {
		t.begun = false
		return []byte{p[0], p[1], 2, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 100}
	}
	return nil
}

func (t *talk) stir(now time.Time) {
	t.active, t.a.used = now, now
	t.gap, t.next = 0, now
}

// wants is how many questions should be under way. Without traffic it is one now and then: the far end cannot speak first.
func (t *talk) wants(now time.Time) int {
	if now.Sub(t.active) < lookupQuiet {
		return max(lookupFew, int(t.want))
	}
	t.want = 0
	if t.out > 0 || now.Before(t.next) {
		return 0
	}
	t.gap = min(4*time.Second, max(100*time.Millisecond, t.gap*2))
	t.next = now.Add(t.gap)
	return 1
}

// pieceOf says which piece of which conversation a packet of the core holds, when it holds one.
func pieceOf(p []byte) (uint64, bool) {
	if len(p) < 18 || p[2] != 1 {
		return 0, false
	}
	return uint64(binary.BigEndian.Uint16(p))<<32 | uint64(binary.BigEndian.Uint32(p[8:])), true
}

func (t *talk) WriteTo(p []byte, _ net.Addr) (int, error) {
	if len(p) == 0 || len(p) > t.a.room {
		return 0, errors.New("too large for a question")
	}
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	select {
	case <-t.done:
		return 0, net.ErrClosed
	default:
	}
	now := time.Now()
	if k, ok := pieceOf(p); ok {
		// The core hands a piece in again after a short wait. It is still standing here, or has only just left.
		if at, gone := t.went[k]; t.stands[k] || gone && now.Sub(at) < 350*time.Millisecond {
			return len(p), nil
		}
		if len(t.queue) >= 600 {
			return len(p), nil
		}
		t.stands[k] = true
		t.queue = append(t.queue, slices.Clone(p))
	} else {
		if t.first = append(t.first, slices.Clone(p)); len(t.first) > 6 { // the later ones say all that the earlier ones did
			t.first = t.first[1:]
		}
	}
	t.stir(now)
	t.a.push(now)
	return len(p), nil
}

func (t *talk) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case b := <-t.in:
		return copy(p, b), lookupAddr, nil
	case <-t.done:
		return 0, nil, net.ErrClosed
	}
}

func (t *talk) Close() error {
	t.once.Do(func() {
		close(t.done)
		t.a.mu.Lock()
		defer t.a.mu.Unlock()
		t.a.talks = slices.DeleteFunc(t.a.talks, func(x *talk) bool { return x == t })
		t.a.used = time.Now()
	})
	return nil
}

func (t *talk) LocalAddr() net.Addr              { return lookupAddr }
func (t *talk) SetDeadline(time.Time) error      { return nil }
func (t *talk) SetReadDeadline(time.Time) error  { return nil }
func (t *talk) SetWriteDeadline(time.Time) error { return nil }
