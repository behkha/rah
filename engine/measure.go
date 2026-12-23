package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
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
	Up    float64 `json:"up"`
	Tries int     `json:"tries"` // pages asked for
	Fails int     `json:"fails"` // pages that did not answer
	Secs  int     `json:"secs"`  // seconds of steady download watched
	Stall int     `json:"stall"` // of those, seconds with almost nothing arriving
}

// Works is the bar for a usable route. Answers alone are not enough: a filter can let small requests through and
// choke anything larger.
func (m Measure) Works() bool { return m.Tries > m.Fails && m.Fails*2 <= m.Tries && m.Down >= 0.5 }

// Score is the time a person waits for a typical bit of use (a page, a photo sent), stretched by how often the route
// failed or stalled. Lower is better.
func (m Measure) Score() float64 {
	if !m.Works() {
		return 1e6
	}
	page := 0.2*m.First + 2.5*m.Open + 20/m.Down
	send := min(4/max(m.Up, 0.05), 20)
	risk := 1 + 5*float64(m.Fails)/float64(m.Tries)
	if m.Secs > 0 {
		risk += 4 * float64(m.Stall) / float64(m.Secs)
	}
	return (page + send) * risk
}

// least is the best score a trial can still reach: whatever has not been measured yet counts as perfect.
func (m Measure) least() float64 {
	if m.Down == 0 {
		m.Down = 1e9
	}
	if m.Up == 0 {
		m.Up = 1e9
	}
	return m.Score()
}

// merge folds a later trial of the same route into this one: rates and times are averaged, failures add up.
func (m Measure) merge(o Measure) Measure {
	if m.Tries == 0 {
		return o
	}
	if o.Tries == 0 {
		return m
	}
	avg := func(a, b float64) float64 { return (a + b) / 2 }
	open := func(a, b float64) float64 {
		if a == 0 || b == 0 {
			return a + b
		}
		return (a + b) / 2
	}
	return Measure{First: open(m.First, o.First), Open: open(m.Open, o.Open), Down: avg(m.Down, o.Down), Up: avg(m.Up, o.Up),
		Tries: m.Tries + o.Tries, Fails: m.Fails + o.Fails, Secs: m.Secs + o.Secs, Stall: m.Stall + o.Stall}
}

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

// open asks for n pages one after another, each on a new connection as a browser would for a new site. With a bar it
// stops at the first page that fails or takes so long that the score cannot come in under the bar any more.
func open(ctx context.Context, dial dialFunc, n int, timeout time.Duration, bar float64, m *Measure) {
	c := httpClient(dial, true, timeout)
	var times []float64
	for range n {
		if ctx.Err() != nil {
			return
		}
		m.Tries++
		d, err := get204(ctx, c)
		if err != nil {
			m.Fails++
			if bar > 0 || 2*m.Fails > n { // too many for a usable route, whatever the rest do
				return
			}
			continue
		}
		if m.First == 0 {
			m.First = d.Seconds()
			if bar > 0 { // the slowest page counts, so a later one may take this long at most
				c.Timeout = min(timeout, max(time.Duration((bar-0.2*m.First)/2.5*float64(time.Second)), time.Millisecond))
			}
		} else {
			times = append(times, d.Seconds())
		}
	}
	if len(times) > 0 {
		m.Open = median(times)
	} else {
		m.Open = m.First
	}
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	return s[len(s)/2]
}

// download reads over three connections until limit bytes or the time is up, and returns Mbit/s.
func download(ctx context.Context, dial dialFunc, limit int64, dur time.Duration) float64 {
	ctx, cancel := context.WithTimeout(ctx, dur+6*time.Second)
	defer cancel()
	const streams = 3
	c := httpClient(dial, true, 0)
	var total atomic.Int64
	var start, end atomic.Int64
	var wg sync.WaitGroup
	for i := range streams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := fetch(ctx, c, int64(i)*4*megabyte, limit)
			if body == nil {
				return
			}
			defer body.Close()
			buf := make([]byte, 64<<10)
			for {
				n, err := body.Read(buf)
				now := time.Now().UnixNano()
				start.CompareAndSwap(0, now)
				if n > 0 {
					end.Store(now)
					if total.Add(int64(n)) >= limit {
						cancel()
						return
					}
				}
				if err != nil || time.Duration(now-start.Load()) >= dur {
					return
				}
			}
		}()
	}
	wg.Wait()
	took := time.Duration(end.Load() - start.Load())
	if total.Load() < 20_000 || took <= 0 {
		return 0
	}
	return float64(total.Load()) * 8 / 1e6 / max(took.Seconds(), 0.05)
}

// fetch asks for size bytes from the next source that is in order. One that fails while another answers over the same
// route is at fault itself and gets a rest.
func fetch(ctx context.Context, c *http.Client, from, size int64) io.ReadCloser {
	first, now := int(turn.Add(1)), time.Now().Unix()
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

// upload sends over three connections and counts only what the far end confirmed. It starts small and grows until one
// batch takes long enough to mean something, so a slow line is not kept busy for minutes. The last batch is the largest:
// a small one measures the distance to the far end, not the line.
func upload(ctx context.Context, dial dialFunc, limit int64, dur time.Duration) float64 {
	c := httpClient(dial, false, 0)
	defer c.CloseIdleConnections()
	rate, size := 0.0, int64(100_000)
	for {
		r, took := send(ctx, c, size, 12*time.Second)
		if r > 0 {
			rate = r
		}
		limit -= 3 * size
		if r == 0 || took > dur/2 || limit/3 < size {
			return rate
		}
		grow := min(max(dur.Seconds()/took.Seconds(), 3), 8)
		size = min(int64(float64(size)*grow), limit/3)
	}
}

// send posts three bodies of the given size at once.
func send(ctx context.Context, c *http.Client, each int64, timeout time.Duration) (mbps float64, took time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data := make([]byte, each)
	rand.Read(data)
	var start, done atomic.Int64
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
				start.CompareAndSwap(0, time.Now().UnixNano())
			}})
			req, err := http.NewRequestWithContext(tctx, "POST", uploadURL, bytes.NewReader(data))
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", clientName)
			req.Header.Set("Content-Type", "application/octet-stream")
			res, err := c.Do(req)
			if err != nil {
				return
			}
			io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10)) // read to the end, so that the connection can be used again
			res.Body.Close()
			if res.StatusCode == 200 {
				done.Add(each)
			}
		}()
	}
	wg.Wait()
	if done.Load() == 0 {
		return 0, 0
	}
	took = time.Duration(time.Now().UnixNano() - start.Load())
	return float64(done.Load()) * 8 / 1e6 / took.Seconds(), took
}

// steady watches a video-like download (8 Mbit/s at most) while asking for a page every second.
func steady(whole context.Context, dial dialFunc, secs int, m *Measure) {
	ctx, cancel := context.WithTimeout(whole, time.Duration(secs)*time.Second)
	defer cancel()
	var got atomic.Int64
	go func() {
		c := httpClient(dial, true, 0)
		buf := make([]byte, 32<<10)
		for ctx.Err() == nil {
			body := fetch(ctx, c, 0, 25*megabyte)
			if body == nil {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			var window int64
			next := time.Now().Add(100 * time.Millisecond)
			for {
				n, err := body.Read(buf)
				got.Add(int64(n))
				if window += int64(n); window >= megabyte/10 {
					time.Sleep(time.Until(next))
					window, next = 0, time.Now().Add(100*time.Millisecond)
				}
				if err != nil {
					break
				}
			}
			body.Close()
		}
	}()
	c := httpClient(dial, true, 4*time.Second)
	var mu sync.Mutex
	var wg sync.WaitGroup
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := int64(0)
	for i := range secs {
		if i < secs-3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := get204(whole, c)
				mu.Lock()
				defer mu.Unlock()
				m.Tries++
				if err != nil {
					m.Fails++
				}
			}()
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
		now := got.Load()
		if i > 0 { // the first second goes into connecting
			m.Secs++
			if now-last < 12_500 {
				m.Stall++
			}
		}
		last = now
	}
	wg.Wait()
}
