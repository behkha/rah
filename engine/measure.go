package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	probeURL  = "https://www.gstatic.com/generate_204"
	uploadURL = "https://speed.cloudflare.com/__up"
	megabyte  = 1_000_000
)

// source is a large file for speed tests.
type source struct {
	url string
	bad atomic.Int64 // left alone until then, in Unix seconds
}

// Requests take turns between large content networks, which carry this easily. The test files of Hetzner, OVH and
// Cloudflare are not here: each refused a server after some searches, and that looks like a bad config.
var sources = []*source{
	{url: "https://cachefly.cachefly.net/100mb.test"},
	{url: "https://dl.google.com/go/go1.21.0.linux-amd64.tar.gz"},                                        // 66 MB
	{url: "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.6.tar.xz"},                               // 140 MB
	{url: "https://ftp.mozilla.org/pub/firefox/releases/128.0/linux-x86_64/en-US/firefox-128.0.tar.bz2"}, // 86 MB
}

var turn atomic.Uint32

// Measure is what one trial of a route found.
type Measure struct {
	First float64 `json:"first"` // seconds until the first page answered
	Open  float64 `json:"open"`  // seconds for a page on a warm route (median)
	Down  float64 `json:"down"`  // Mbit/s
	Up    float64 `json:"up"`    // the same, 0 when nobody has looked
	Tries int     `json:"tries"` // pages asked for
	Fails int     `json:"fails"` // pages that did not answer
}

// Works is the bar for a usable route. Answers alone are not enough: a filter can let small requests through and
// choke anything larger.
func (m Measure) Works() bool { return m.Tries > m.Fails && m.Fails*2 <= m.Tries && m.Down >= 0.5 }

// Score is the time a person waits for a typical bit of use (a page, a photo sent), stretched by how often the route
// failed. Lower is better.
func (m Measure) Score() float64 {
	if !m.Works() {
		return 1e6
	}
	return m.page() + min(4/max(m.Up, 0.05), 20)*m.risk()
}

// page is the part of the score that has nothing to do with sending.
func (m Measure) page() float64 { return (0.2*m.First + 2.5*m.Open + 20/max(m.Down, 0.05)) * m.risk() }

func (m Measure) risk() float64 { return 1 + 5*float64(m.Fails)/float64(max(m.Tries, 1)) }

func get204(ctx context.Context, c *http.Client) (time.Duration, error) {
	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, "GET", probeURL, nil)
	if err != nil {
		return 0, err
	}
	res, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		return 0, fmt.Errorf("answer %d", res.StatusCode)
	}
	return time.Since(t0), nil
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	return s[len(s)/2]
}

// loader makes the connections for a download test, to three hosts from the given one on. With them all routes of a heat begin at the
// same time, however many trips a new connection takes them.
func loader(ctx context.Context, dial dialFunc, host int, wait time.Duration) *http.Client {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	c := browser(dial, false, 0)
	var wg sync.WaitGroup
	for k := range 3 {
		wg.Go(func() {
			if body := fetch(ctx, c, host+k, 0, 1); body != nil {
				io.Copy(io.Discard, body) // read to the end, so that the connection can be used again
				body.Close()
			}
		})
	}
	wg.Wait()
	return c
}

// loads says whether a tunnel carries more than a greeting: 150 KB within the limit.
func loads(ctx context.Context, dial dialFunc, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	const enough = 150 << 10
	c := browser(dial, true, limit)
	defer c.CloseIdleConnections()
	body := fetch(ctx, c, int(turn.Add(1)), 0, enough)
	if body == nil {
		return false
	}
	defer body.Close()
	n, _ := io.Copy(io.Discard, io.LimitReader(body, enough))
	return n == enough
}

// pull downloads over several routes at the same time and returns the Mbit/s each of them got. Every route has the three connections
// its loader made and a clock of its own: dur, from its first byte on. One that begins long after the others is cut short. wait is how
// long the first may take to begin, and most ends it for all, in bytes that came in together.
func pull(ctx context.Context, routes []*http.Client, host int, dur, wait time.Duration, most int64) []float64 {
	const late = 600 * time.Millisecond
	ctx, stop := context.WithTimeout(ctx, dur+wait)
	defer stop()
	out := make([]float64, len(routes))
	var all, begun atomic.Int64
	var wg sync.WaitGroup
	for i, c := range routes {
		wg.Go(func() {
			ctx, end := context.WithCancel(ctx)
			defer end()
			defer c.CloseIdleConnections()
			var got, start atomic.Int64
			var legs sync.WaitGroup
			for k := range 3 {
				legs.Go(func() {
					body := fetch(ctx, c, host+k, int64(k)*4*megabyte, 25*megabyte)
					if body == nil {
						return
					}
					defer body.Close()
					for buf := make([]byte, 64<<10); ; {
						n, err := body.Read(buf)
						now := time.Now().UnixNano()
						if n > 0 && start.CompareAndSwap(0, now) {
							time.AfterFunc(dur, end)
							if begun.CompareAndSwap(0, now) {
								time.AfterFunc(dur+late, stop)
							}
						}
						got.Add(int64(n))
						if all.Add(int64(n)) >= most {
							stop()
						}
						if err != nil {
							return
						}
					}
				})
			}
			legs.Wait()
			took := time.Duration(time.Now().UnixNano() - start.Load())
			if all.Load() < most && begun.Load()+int64(dur+late) > time.Now().UnixNano() {
				took = max(took, dur) // it broke off by itself: the rest of its time counts as well
			}
			if got.Load() > 0 {
				out[i] = float64(got.Load()) * 8 / 1e6 / took.Seconds()
			}
		})
	}
	wg.Wait()
	return out
}

// fetch asks for size bytes from the given source, or the next one that is in order. One that fails while another answers
// over the same route is at fault itself and gets a rest.
func fetch(ctx context.Context, c *http.Client, first int, from, size int64) io.ReadCloser {
	now := time.Now().Unix()
	var failed []*source
	for _, resting := range []bool{false, true} { // when all are resting, better one of them than none
		for i := range sources {
			s := sources[(first+i)%len(sources)]
			if (s.bad.Load() > now) != resting {
				continue
			}
			if body := s.ask(ctx, c, from, size); body != nil {
				for _, f := range failed {
					f.bad.Store(now + 15*60)
				}
				return body
			}
			if ctx.Err() != nil {
				return nil
			}
			failed = append(failed, s)
		}
	}
	return nil
}

func (s *source) ask(ctx context.Context, c *http.Client, from, size int64) io.ReadCloser {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, "GET", s.url, nil)
	if err != nil {
		cancel()
		return nil
	}
	req.Header.Set("User-Agent", clientName)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, from+size-1))
	slow := time.AfterFunc(4*time.Second, cancel) // for the answer to begin
	res, err := c.Do(req)
	if !slow.Stop() || err != nil {
		if err == nil {
			res.Body.Close()
		}
		cancel()
		return nil
	}
	if res.StatusCode != 200 && res.StatusCode != 206 {
		res.Body.Close()
		cancel()
		return nil
	}
	return &endingBody{res.Body, cancel}
}

// endingBody releases the request's context when the body is closed.
type endingBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *endingBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }

// uploader makes the connections for an upload test, so that they are there when it begins.
func uploader(ctx context.Context, dial dialFunc, wait time.Duration) *http.Client {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	c := browser(dial, false, 0)
	c.Transport.(*http.Transport).MaxIdleConnsPerHost = uploads
	var wg sync.WaitGroup
	for range uploads {
		wg.Go(func() { post(ctx, c, 1) })
	}
	wg.Wait()
	return c
}

const uploads = 6 // connections side by side

// push uploads for dur and returns Mbit/s. Each connection sends one body after the other, the next half as large again as the one
// before. Only what the far end has confirmed counts, and of that what it confirmed in the later half: the first answers measure how
// far away it is. Without any answer by the end of dur it goes on for up to wait more, until the first one.
func push(ctx context.Context, c *http.Client, size int64, dur, wait time.Duration, most int64) float64 {
	type answer struct {
		at    time.Duration
		bytes int64
	}
	ctx, end := context.WithTimeout(ctx, dur+wait)
	defer end()
	var mu sync.Mutex
	var answers []answer
	var all int64
	start := time.Now()
	time.AfterFunc(dur, func() {
		mu.Lock()
		defer mu.Unlock()
		if len(answers) > 0 {
			end()
		}
	})
	var legs sync.WaitGroup
	for range uploads {
		legs.Go(func() {
			for z := size; post(ctx, c, z); z = min(z*3/2, 8*megabyte) {
				mu.Lock()
				at := time.Since(start)
				answers, all = append(answers, answer{at, z}), all+z
				if at >= dur || all >= most {
					end()
				}
				mu.Unlock()
			}
		})
	}
	legs.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(answers) == 0 {
		return 0
	}
	slices.SortFunc(answers, func(a, b answer) int { return cmp.Compare(a.at, b.at) })
	last, from, bytes := answers[len(answers)-1].at, time.Duration(0), int64(0)
	for _, a := range answers {
		if a.at <= last/2 {
			from = a.at
		} else {
			bytes += a.bytes
		}
	}
	return float64(bytes) * 8 / 1e6 / max(last-from, 100*time.Millisecond).Seconds()
}

// post sends one body of noise and says whether the far end has it.
func post(ctx context.Context, c *http.Client, size int64) bool {
	req, err := http.NewRequestWithContext(ctx, "POST", uploadURL, io.LimitReader(noise{}, size))
	if err != nil {
		return false
	}
	req.ContentLength = size
	req.Header.Set("User-Agent", clientName)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10)) // read to the end, so that the connection can be used again
	res.Body.Close()
	return res.StatusCode == 200
}

// noise is what uploads consist of: nothing on the way can make it smaller.
type noise struct{}

var block = func() []byte { b := make([]byte, 256<<10); rand.Read(b); return b }()

func (noise) Read(p []byte) (int, error) { return copy(p, block), nil }
