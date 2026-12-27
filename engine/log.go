package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	dnstypes "github.com/xtls/xray-core/app/dns/types"
	xlog "github.com/xtls/xray-core/common/log"
	"golang.org/x/net/dns/dnsmessage"
)

// The log is for whoever looks into a drop afterwards: what the line did, which route was in use, what failed and why the
// app moved. It is a plain file beside the app's data, rah.log, with the one before it as rah.1.log.
//
// It holds no link, key or ID, no address or domain of a server and no site anybody went to. tidy takes them out of every
// line, the core's own messages included, so that a person can send the file to someone who helps them.

const logMost = 2 << 20 // bytes in one file, some weeks

type logLine struct {
	T    time.Time `json:"t"`
	Text string    `json:"x"`
}

var journal struct {
	sync.Mutex
	path string // the app's file
	// The helper has the system's rights and must not write where others can put a file in its way. It keeps its lines
	// until the app fetches them with the next answer. On Windows several people can run the app, so it keeps each line for
	// the one whose tunnel it is about.
	helper bool
	person string               // who started a tunnel last
	others bool                 // somebody else had one before
	kept   map[string][]logLine // by person. Those of "" are nobody's yet and go to the first who starts a tunnel
}

// note writes a line. Where neither a file nor the helper's store is set up, as in cmd/lab, it writes nothing.
func note(format string, a ...any) { noteFor("", format, a...) }

// noteFor writes a line about what somebody asked the helper for. It is theirs, whoever has the tunnel.
func noteFor(who, format string, a ...any) {
	record(who, logLine{time.Now(), fmt.Sprintf(format, a...)})
}

// record puts a line into the app's file, or into what the helper keeps for who. "" is the one whose tunnel it is.
func record(who string, e logLine) {
	e.Text = tidy(e.Text)
	journal.Lock()
	defer journal.Unlock()
	if journal.helper {
		if who == "" && journal.others && strings.HasSuffix(e.Text, "operation was canceled") {
			return // it may be about somebody else's tunnel: some connections of a closed core give up only later
		}
		who = first(who, journal.person)
		// A request can hold any text, and what does not get through stays here. The copy lets go of the rest.
		e.Text = strings.Clone(e.Text[:min(len(e.Text), 4000)])
		if journal.kept[who] = append(journal.kept[who], e); len(journal.kept[who]) > 400 {
			journal.kept[who] = slices.Delete(journal.kept[who], 0, 100)
		}
		return
	}
	if journal.path == "" {
		return
	}
	if st, err := os.Stat(journal.path); err == nil && st.Size() > logMost {
		os.Rename(journal.path, strings.TrimSuffix(journal.path, ".log")+".1.log")
	}
	f, err := os.OpenFile(journal.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\n", e.T.Local().Format("2006-01-02 15:04:05.0"), e.Text)
}

// claim makes who the one whose tunnel it is from now on. What was counted in the one before is summed up for whoever had it,
// and what is nobody's yet goes along.
func claim(who string) {
	heard.turn(true)
	journal.Lock()
	defer journal.Unlock()
	journal.others = journal.others || journal.person != "" && journal.person != who
	journal.person = who
	journal.kept[who] = append(journal.kept[who], journal.kept[""]...)
	delete(journal.kept, "")
}

// fetched hands over what the helper has kept for who.
func fetched(who string) []logLine {
	journal.Lock()
	defer journal.Unlock()
	defer delete(journal.kept, who)
	return journal.kept[who]
}

// returned takes back lines that did not get through, because the app stopped waiting or is gone. They wait for the next
// question of the same person.
func returned(who string, lines []logLine) {
	journal.Lock()
	defer journal.Unlock()
	journal.kept[who] = append(lines, journal.kept[who]...)
}

var (
	hidePages = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`) // links and web addresses
	hideIDs   = regexp.MustCompile(`(?i)[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	hideIPs   = regexp.MustCompile(`(?:edge )?\d{1,3}(?:\.\d{1,3}){3}|(?i:[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7})`)
	hideNames = regexp.MustCompile(`(?i)[a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.[a-z][a-z0-9_-]+`)
	hideKeys  = regexp.MustCompile(`[A-Za-z0-9+/_=-]{20,}`)
)

// tidy takes out of a line what must not be in the log.
func tidy(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = hidePages.ReplaceAllString(s, "<address>")
	s = hideIDs.ReplaceAllString(s, "<id>")
	s = hideIPs.ReplaceAllStringFunc(s, func(x string) string {
		at, edge := strings.CutPrefix(x, "edge ")
		if edge && isCloudflare(at) {
			return x // where a route enters Cloudflare, see words; in any other place it may be a site behind it
		}
		a, err := netip.ParseAddr(at)
		if err != nil || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || publicDNS[at] != "" || at == iranDNS {
			return x // no address, or one that says nothing about anybody
		}
		return strings.TrimSuffix(x, at) + "<address>"
	})
	s = hideNames.ReplaceAllStringFunc(s, func(x string) string {
		if strings.HasSuffix(x, ".go") { // a line of code, in a crash
			return x
		}
		return "<name>"
	})
	return hideKeys.ReplaceAllStringFunc(s, func(x string) string {
		if strings.ContainsFunc(x, unicode.IsDigit) && strings.ContainsFunc(x, unicode.IsUpper) && strings.ContainsFunc(x, unicode.IsLower) {
			return "<key>"
		}
		return x
	})
}

// why is an error without the address that was asked for.
func why(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// label is what the log calls a config: its kind and port and the start of its key in state.json. The name a person gave it
// may well be its server's address.
func (c *Config) label() string { return c.Link.Label() + " " + c.Key[:4] }

func (a *App) words(p Pick) string {
	what, at := "a config that is gone", "its own address"
	if c := a.has(p.Config); c != nil {
		what = c.label()
	}
	if isCloudflare(p.Addr) {
		at = "edge " + p.Addr
	}
	return fmt.Sprintf("%s at %s (%s)", what, at, p.Setup.Words())
}

// unnamed is a message of the window with labels in place of names, those of remembered routes too: a config may have been
// renamed since. Call with mu held.
func (a *App) unnamed(text string) string {
	labels := map[string]string{}
	a.store.read(func(d *data) {
		for _, n := range d.Networks {
			for _, p := range n.Picks {
				labels[p.Name] = "config " + p.Config[:min(4, len(p.Config))]
			}
		}
	})
	for _, c := range a.configs {
		labels[c.Name] = c.label()
	}
	names := slices.SortedFunc(maps.Keys(labels), func(x, y string) int { return len(y) - len(x) }) // "ws 2" before "ws"
	for _, name := range names {
		if len(name) > 2 {
			text = strings.ReplaceAll(text, name, labels[name])
		}
	}
	return text
}

// fetchNotes gets what the helper has to say. It asks over a channel of its own: on the one that holds the tunnel a single
// late answer would spoil every later one.
func fetchNotes() {
	h, err := openHelper()
	if err != nil {
		note("the helper does not answer: %v", err)
		return
	}
	h.close()
}

// catchCrash writes down a crash of an earlier run and has the next one, should there be one, put into the file at path.
func catchCrash(path string) {
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		lines := strings.Split(string(b), "\n")
		note("an earlier run crashed: %s", strings.Join(lines[:min(len(lines), 14)], " | "))
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close()
	}
}

// ---- what the core reports, in the helper ----

const sumEvery = 5 * time.Minute

// coreNotes hears the core of the running connection. It writes each kind of failure down when it first comes up, and at the
// end of five minutes how often it came again.
type coreNotes struct {
	mu            sync.Mutex
	since         time.Time
	seen          map[string]int
	asked, failed int // lookups
	slowest       time.Duration
	shared        int // UDP flows of lookups and of other traffic that came in from one address, where lookups can get lost
	owned, orphan int // flows whose app was looked for because of the rules, and those without one to be found
	longest       time.Duration
}

var heard coreNotes

func (*coreNotes) Severity() xlog.Severity { return xlog.Severity_Info }

var (
	corePrefix = regexp.MustCompile(`^\[\w+\] (\[\d+\] )?`)
	ownPort    = regexp.MustCompile(`:\d+->`)
)

func (n *coreNotes) Handle(m xlog.Message) {
	switch m := m.(type) {
	case *xlog.DNSLog:
		n.mu.Lock()
		defer n.mu.Unlock()
		n.asked++
		n.slowest = max(n.slowest, m.Elapsed)
		var code dnstypes.RCodeError
		if m.Error == nil || errors.Is(m.Error, dnstypes.ErrEmptyResponse) || errors.As(m.Error, &code) && dnsmessage.RCode(code) == dnsmessage.RCodeNameError {
			return // answered, if only that there is no such name
		}
		n.failed++
		n.failure(fmt.Sprintf("name server %s: %v", m.Server, m.Error))
	case *xlog.GeneralMessage:
		text := m.String()
		n.mu.Lock()
		defer n.mu.Unlock()
		if strings.Contains(text, "processing from udp:") && strings.Contains(text, " from udp:"+nameSide+":") != strings.Contains(text, " to udp:"+tunDNS+":") {
			n.shared++
		}
		if m.Severity > xlog.Severity_Warning && !strings.Contains(text, "failed to process outbound traffic") {
			return // hundreds a minute, each with the site somebody goes to
		}
		n.failure(ownPort.ReplaceAllString(corePrefix.ReplaceAllString(text, ""), "->"))
	}
}

// owner counts a look for the app a flow is from.
func (n *coreNotes) owner(took time.Duration, found bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.owned++; !found {
		n.orphan++
	}
	n.longest = max(n.longest, took)
}

// failure counts one kind of failure. Call with mu held.
func (n *coreNotes) failure(text string) {
	text = tidy(text)
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300])
	}
	if n.seen == nil {
		n.seen = map[string]int{}
	}
	if n.seen[text] == 0 && len(n.seen) >= 12 {
		text = "other failures"
	}
	if n.seen[text]++; n.seen[text] == 1 {
		note("core: %s", text)
	}
}

// turn sums up when five minutes are over, or at once when all is true. It is called with every request of the app, so every
// few seconds.
func (n *coreNotes) turn(all bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.since.IsZero() {
		n.since = time.Now()
	}
	if !all && time.Since(n.since) < sumEvery {
		return
	}
	for text, count := range n.seen {
		if count > 1 {
			note("core, %d more since %s: %s", count-1, n.since.Format("15:04:05"), text)
		}
	}
	if n.asked > 0 {
		note("lookups since %s: %d, %d without an answer, slowest %.1f s", n.since.Format("15:04:05"), n.asked, n.failed, n.slowest.Seconds())
	}
	if n.owned > 0 {
		note("apps looked for since %s: %d, %d not found, longest %.0f ms", n.since.Format("15:04:05"), n.owned, n.orphan, n.longest.Seconds()*1000)
	}
	if n.shared > 0 {
		note("LOOKUPS CAN GET LOST: they and other traffic came from one address, %d times", n.shared)
	}
	n.since, n.seen, n.asked, n.failed, n.slowest, n.shared = time.Now(), nil, 0, 0, 0, 0
	n.owned, n.orphan, n.longest = 0, 0, 0
}

// ---- how the connection does, in the app ----

// watch sums up the checks of a running connection. While all is well that makes one line in five minutes.
type watch struct {
	pages []float64 // seconds each took
	good  time.Time // when the last one came
	turns int

	mu     sync.Mutex // for the rest, which a check beside keep fills in
	busy   bool
	over   bool // the connection is gone
	opened []float64
	named  float64   // the slowest lookup
	bad    time.Time // programs get no page since then
}

// page counts a page that came through the local port.
func (w *watch) page(took time.Duration) {
	w.good = time.Now()
	if w.pages = append(w.pages, took.Seconds()); len(w.pages) < int(sumEvery/healthEvery) {
		return
	}
	text := fmt.Sprintf("fine: %d pages, %.2f s, slowest %.2f s", len(w.pages), median(w.pages), slices.Max(w.pages))
	w.mu.Lock()
	if len(w.opened) > 0 {
		text += fmt.Sprintf("; the way programs open them %d, %.2f s, slowest lookup %.2f s", len(w.opened), median(w.opened), w.named)
	}
	w.opened, w.named = nil, 0
	w.mu.Unlock()
	w.pages = nil
	note("%s", text)
}

var portals = []string{"www.gstatic.com", "cp.cloudflare.com", "connectivitycheck.gstatic.com", "www.google.com", "clients3.google.com"}

// programs opens a page once a minute the way any program does: the name from the computer, the connection over the virtual
// card. The check of the route goes through the local port and leaves the name to the far end, so it stays content while
// the computer's own lookups are dead. This one changes nothing, it only writes down what programs meet. What the person's rules
// send past the tunnel says nothing about it.
func (w *watch) programs(ctx context.Context, s Spec) {
	w.turns++
	hosts := slices.DeleteFunc(slices.Clone(portals), func(h string) bool { return !s.tunnels(h) })
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy || w.turns%4 != 1 || len(hosts) == 0 {
		return
	}
	w.busy = true
	host := hosts[w.turns/4%len(hosts)] // another one each time: the computer remembers a name for some minutes
	go func() {
		var asked, named atomic.Int64
		ctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{DNSStart: func(httptrace.DNSStartInfo) { asked.Store(time.Now().UnixNano()) },
			DNSDone: func(httptrace.DNSDoneInfo) { named.Store(time.Now().UnixNano()) }})
		t0 := time.Now()
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+host+"/generate_204", nil)
		if err == nil {
			var res *http.Response
			if res, err = c.Do(req); err == nil {
				if res.Body.Close(); res.StatusCode != http.StatusNoContent {
					err = fmt.Errorf("answer %d", res.StatusCode)
				}
			}
		}
		took := time.Since(t0)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.busy = false
		switch {
		case w.over || ctx.Err() != nil:
		case err != nil:
			if w.bad.IsZero() {
				w.bad = t0
			}
			at := "opening the page"
			var unknown *net.DNSError
			if named.Load() == 0 || errors.As(err, &unknown) {
				at = "looking up the name"
			}
			note("PROGRAMS GET NO PAGE, while the route answers: %s took over %.1f s: %v", at, took.Seconds(), why(err))
		default:
			if !w.bad.IsZero() {
				note("programs get pages again after %.0f s", time.Since(w.bad).Seconds())
				w.bad = time.Time{}
			}
			w.opened, w.named = append(w.opened, took.Seconds()), max(w.named, time.Duration(named.Load()-asked.Load()).Seconds())
		}
	}()
}

func (w *watch) end() { w.mu.Lock(); w.over = true; w.mu.Unlock() }
