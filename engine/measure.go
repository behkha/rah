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

// Not Cloudflare's speed test: it slows down heavy users, which looks like a bad config. Requests take turns between the
// hosts for the same reason. OVH's file is 12.5 MB.
var downloadURLs = []string{"https://nbg1-speed.hetzner.com/100MB.bin", "https://proof.ovh.net/files/100Mb.dat",
	"https://fsn1-speed.hetzner.com/100MB.bin", "https://hel1-speed.hetzner.com/100MB.bin"}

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

// open asks for n pages one after another, each on a new connection as a browser would for a new site.
func open(ctx context.Context, dial dialFunc, n int, timeout time.Duration, m *Measure) {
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
			continue
		}
		if m.First == 0 {
			m.First = d.Seconds()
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

func fetch(ctx context.Context, c *http.Client, from, size int64) io.ReadCloser {
	first := int(turn.Add(1))
	for i := range downloadURLs {
		u := downloadURLs[(first+i)%len(downloadURLs)]
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil
		}
		req.Header.Set("User-Agent", clientName)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, from+size-1))
		res, err := c.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		if res.StatusCode == 200 || res.StatusCode == 206 {
			return res.Body
		}
		res.Body.Close()
	}
	return nil
}

// upload sends over three connections and counts only what the far end confirmed. It starts small and grows until one
// batch takes long enough to mean something, so a slow line is not kept busy for minutes.
func upload(ctx context.Context, dial dialFunc, limit int64, dur time.Duration) float64 {
	rate, size := 0.0, int64(100_000)
	for sent := int64(0); ; {
		r, took := send(ctx, dial, size, 12*time.Second)
		if r > 0 {
			rate = r
		}
		sent += 3 * size
		if r == 0 || took > dur/2 || sent >= limit {
			return rate
		}
		grow := min(max(dur.Seconds()/took.Seconds(), 2), 10)
		size = min(int64(float64(size)*grow), max((limit-sent)/3, 100_000))
	}
}

// send posts three bodies of the given size at once.
func send(ctx context.Context, dial dialFunc, each int64, timeout time.Duration) (mbps float64, took time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data := make([]byte, each)
	rand.Read(data)
	c := httpClient(dial, true, 0)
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
func steady(ctx context.Context, dial dialFunc, secs int, m *Measure) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()
	var got atomic.Int64
	go func() {
		c := httpClient(dial, true, 0)
		buf := make([]byte, 32<<10)
		for ctx.Err() == nil {
			body := fetch(ctx, c, 0, 12*megabyte)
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
				_, err := get204(context.WithoutCancel(ctx), c)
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
