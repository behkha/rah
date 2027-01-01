package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// New versions come from the project's page on GitHub and from nowhere else. The app fetches the file a person would fetch there and puts
// it in its own place: on a Mac by itself, on Windows through the installer, which Windows asks about. Wails brings an updater along, but
// that one exchanges the program's own file. On Windows it lies where only an administrator can write, and a service runs from it.

// Releases is the page the versions are on.
const Releases = "https://github.com/behkha/rah/releases"

// Where the app asks for them. A program that runs cannot be told to ask elsewhere, by its files or its surroundings: only who builds it
// can, which is how build/test tries an update to a version that is not out.
var (
	askedAt = Releases
	factsAt = "https://api.github.com/repos/behkha/rah/releases/tags/v"
)

// Release is a version of the app that is newer than this one.
type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes,omitempty"` // what is new in it, in Markdown
	Size    int64  `json:"size,omitempty"`  // of the file for this system
	Hash    string `json:"hash,omitempty"`  // its SHA-256 as GitHub gives it, empty as long as only the version is known
}

// update is how far this copy is with a newer version. Each version has one of its own: what still runs for an older one writes
// into that, where nobody looks any more.
type update struct {
	asked   time.Time          // when it last asked for one
	facts   *Release           // what GitHub has said in this run. What an earlier one wrote down any program of the same person can have changed
	end     context.CancelFunc // ends a download, nil when none is under way
	over    chan struct{}      // closed when the last download has let go of the file
	got     atomic.Int64       // bytes that are here
	placing bool               // it is being put in this one's place
	trouble string             // why the last try ended
}

var (
	versionText = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){1,3}$`) // nothing else becomes a part of a path
	errDisk     = errors.New("the file cannot be written")
	errCrowded  = errors.New("GitHub has too many questions from this address. Try again in an hour")
	errChanged  = errors.New("the file is not the one GitHub has. Download it once more")
)

// newer compares two versions number by number.
func newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		at := func(v []string) (n int) {
			if i < len(v) {
				n, _ = strconv.Atoi(v[i])
			}
			return
		}
		if c := cmp.Compare(at(x), at(y)); c != 0 {
			return c > 0
		}
	}
	return false
}

// ---- finding one ----

// watchUpdates asks once a day for a newer version, and every hour as long as there was no full answer.
func (a *App) watchUpdates() {
	a.mu.Lock()
	due := a.online() && time.Since(a.update.asked) > time.Hour
	a.mu.Unlock()
	a.store.read(func(d *data) { due = due && !d.NoLook && time.Since(d.Looked).Abs() > 24*time.Hour }) // the clock may have been ahead
	if !due {
		return
	}
	a.set(func() { a.update.asked = time.Now() })
	go func() {
		a.Look(a.root)
		off := false
		if a.store.read(func(d *data) { off = d.NoLook }); off { // switched off meanwhile
			a.keepRelease(nil)
		}
	}()
}

// Look asks GitHub which version is the newest, and keeps what it says about one that is newer than this.
func (a *App) Look(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	v, err := a.newest(ctx)
	if err != nil {
		note("update: which version is the newest is not known: %v", why(err))
		return err
	}
	if !newer(v, Version) {
		a.keepRelease(nil)
		a.store.change(func(d *data) { d.Looked = time.Now() })
		return nil
	}
	r := a.release()
	if r == nil || r.Version != v {
		r = &Release{Version: v}
		note("update: %s is out, this is %s", v, Version)
		a.keepRelease(r) // the version alone is worth showing
	}
	if r.Hash == "" {
		if err := a.describe(ctx, r); err != nil { // asked for again. What a download has learned meanwhile stays
			note("update: no more is known about it: %v", why(err))
			return nil
		}
		if !a.learn(r) {
			return nil // thrown away meanwhile: the next look asks anew
		}
	}
	a.store.change(func(d *data) { d.Looked = time.Now() })
	return nil
}

// newest takes the version from where the page of the newest one leads to. GitHub's interface for programs would say it as well,
// but it turns an address away after sixty questions an hour, and many people come from the address of one server.
func (a *App) newest(ctx context.Context) (string, error) {
	a.mu.Lock()
	online := a.online()
	a.mu.Unlock()
	if !online {
		return "", errOffline
	}
	c, err := a.github(20*time.Second, false)
	if err != nil {
		return "", err
	}
	onward := c.CheckRedirect
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if strings.Contains(r.URL.Path, "/releases/tag/") {
			return http.ErrUseLastResponse
		}
		return onward(r, via) // the project has a new name or a new owner, and GitHub leads there
	}
	res, err := ask(ctx, c, askedAt+"/latest", "")
	if err != nil {
		return "", errors.New("GitHub gives no answer")
	}
	res.Body.Close()
	to, err := res.Location()
	if err != nil {
		return "", fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	v, ok := strings.CutPrefix(path.Base(to.Path), "v")
	if !ok || !versionText.MatchString(v) {
		return "", errors.New("GitHub names no version")
	}
	return v, nil
}

// describe asks GitHub for what is new in a version, and for the size and the SHA-256 of its file for this system.
func (a *App) describe(ctx context.Context, r *Release) error {
	err := a.describeBy(ctx, r, false)
	if errors.Is(err, errCrowded) { // it answers each address sixty times an hour. Many people share the server's, and the line has another one
		if a.describeBy(ctx, r, true) == nil {
			err = nil
		}
	}
	return err
}

func (a *App) describeBy(ctx context.Context, r *Release, line bool) error {
	c, err := a.github(20*time.Second, line)
	if err != nil {
		return err
	}
	res, err := ask(ctx, c, factsAt+r.Version, "")
	if err != nil {
		return errors.New("GitHub gives no answer")
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 429 {
		return errCrowded
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	var facts struct {
		Body   string
		Assets []struct {
			Name, Digest string
			Size         int64
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&facts); err != nil {
		return errors.New("GitHub's answer broke off")
	}
	for _, f := range facts.Assets {
		hash, ok := strings.CutPrefix(f.Digest, "sha256:")
		if b, err := hex.DecodeString(hash); f.Name == installer && ok && err == nil && len(b) == sha256.Size && f.Size > 0 {
			r.Hash, r.Size = strings.ToLower(hash), f.Size
			// How to install it comes last in the text, after a line of its own. The app does that.
			r.Notes, _, _ = strings.Cut(strings.ReplaceAll(facts.Body, "\r\n", "\n"), "\n\nInstall ")
			r.Notes = strings.TrimSpace(strings.ToValidUTF8(r.Notes[:min(len(r.Notes), 8000)], ""))
			said := *r
			a.set(func() {
				if now := a.release(); now != nil && now.Version == r.Version {
					a.update.facts = &said
				}
			})
			return nil
		}
	}
	return errors.New("GitHub has no file for this system yet")
}

// github is a client for GitHub, on the plain line even while there is a connection when line says so. There names are looked up without
// the line's own name server, which may lie.
func (a *App) github(limit time.Duration, line bool) (*http.Client, error) {
	c, err := a.webBy(limit, line)
	if err != nil {
		return nil, err
	}
	t := c.Transport.(*http.Transport)
	plain := t.DialContext
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil {
			if at := lookup(ctx, plain, host); len(at) > 0 {
				addr = net.JoinHostPort(at[0], port)
			}
		}
		return plain(ctx, network, addr)
	}
	return c, nil
}

func ask(ctx context.Context, c *http.Client, address, part string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", clientName)
	if part != "" {
		req.Header.Set("Range", part)
	}
	return c.Do(req)
}

// ---- keeping it ----

// release is the newer version that is known, or nil.
func (a *App) release() (r *Release) {
	a.store.read(func(d *data) {
		if d.Release != nil && versionText.MatchString(d.Release.Version) {
			c := *d.Release
			r = &c
		}
	})
	return
}

// updates is the folder for the files of new versions. Everything in it may be thrown away.
func (a *App) updates() string { return filepath.Join(filepath.Dir(a.store.path), "update") }

// file is where the installer of a version goes: into a folder of its own, where it finds nothing beside it that it could pick up.
func (a *App) file(r *Release) string { return filepath.Join(a.updates(), r.Version, installer) }

// learn keeps what has come out about a version, unless another one is the newest by now. It says whether it still is.
func (a *App) learn(r *Release) (still bool) {
	a.store.change(func(d *data) {
		if still = d.Release != nil && d.Release.Version == r.Version; still {
			c := *r
			d.Release = &c
		}
	})
	return
}

// keepRelease stores the newest version there is, or that there is none, and throws away what is here of any other. What is known
// about that version already stays.
func (a *App) keepRelease(r *Release) {
	known := false
	a.set(func() { // both at once: a download that starts now belongs to the version it finds
		a.store.change(func(d *data) {
			if known = r != nil && d.Release != nil && d.Release.Version == r.Version; known {
				return
			}
			if d.Release = nil; r != nil {
				c := *r
				d.Release = &c
			}
		})
		if known {
			return
		}
		if a.update.end != nil {
			a.update.end()
		}
		a.update = &update{asked: a.update.asked}
	})
	if known {
		return
	}
	old, _ := os.ReadDir(a.updates())
	for _, e := range old {
		if r == nil || e.Name() != r.Version {
			os.RemoveAll(filepath.Join(a.updates(), e.Name()))
		}
	}
	if r == nil {
		os.Remove(a.updates())
	}
}

// stayed is how long a new version has to run before the one before it is thrown away: long enough to have connected.
const stayed = 20 * time.Second

// proven says that this version runs. From then on there is no way back to the one before. Whoever watches over the exchange sees that in
// one step: the program can end at any moment after this, and half an old version must not get its place back.
func (a *App) proven() {
	a.mu.Lock()
	gone := setAside(a.before)
	a.before = nil
	a.mu.Unlock()
	for _, d := range gone {
		os.RemoveAll(d) // the next start does it where this one ends before that
	}
}

// findUpdate looks at the start what an earlier run has left of a newer version. By now this may be that version.
func (a *App) findUpdate() {
	greet := func(kind, text string) {
		a.set(func() { a.hello = &Note{Kind: kind, Text: text}; a.note = a.hello })
	}
	before, back := leftBehind(filepath.Dir(a.store.path))
	a.set(func() { a.before = before })
	if newer(back, Version) {
		note("update: %s did not stay open. This is %s again", back, Version)
		greet("warn", "Rah "+back+" did not stay open on "+thisOne+", so "+Version+" is back.")
		a.proven()
	} else if len(before) > 0 {
		go func() { pause(a.root, stayed); a.proven() }()
	}
	a.mu.Lock()
	u := a.update
	a.mu.Unlock()
	r := a.release()
	if r == nil || !newer(r.Version, Version) {
		if r != nil && r.Version == Version {
			note("update: this is %s now", Version)
			greet("good", "Rah is "+Version+" now.")
		}
		a.keepRelease(nil)
		return
	}
	got := sizeOf(a.file(r))
	if got == 0 {
		got = sizeOf(a.file(r) + ".part")
	}
	u.got.Store(got)
	a.set(func() {})
}

func sizeOf(file string) int64 {
	if st, err := os.Stat(file); err == nil {
		return st.Size()
	}
	return 0
}

// check says whether a file is the one GitHub has.
func check(file, hash string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return checkOpen(f, hash)
}

func checkOpen(f io.Reader, hash string) error {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		return errChanged
	}
	return nil
}

// ---- fetching it and putting it in this one's place ----

// Update does all of it. A part that is here already stays, so a download goes on where it ended.
func (a *App) Update() {
	var r *Release
	var u *update
	var ctx context.Context
	var last, over chan struct{}
	a.set(func() {
		if r = a.release(); r != nil && a.root != nil && a.update.end == nil && !a.update.placing {
			u = a.update
			ctx, u.end = context.WithCancel(a.root)
			u.trouble = ""
			last, over = u.over, make(chan struct{})
			u.over = over
		}
	})
	if u == nil {
		return
	}
	go func() {
		defer close(over)
		if last != nil {
			<-last // it was stopped a moment ago, and two must not write to one file
		}
		err := a.fetch(ctx, u, r)
		here := false
		a.set(func() {
			if ctx.Err() != nil {
				return // stopped, by the person or because of a newer one
			}
			u.end()
			if u.end = nil; err != nil {
				u.trouble = capital(err.Error()) + "."
				note("update: the download ended: %v", why(err))
			}
			here = err == nil
			u.placing = here
		})
		if here {
			a.place(u, r)
		}
		if now := a.release(); now == nil || now.Version != r.Version { // on Windows a file that is open could not be thrown away
			os.RemoveAll(filepath.Dir(a.file(r)))
		}
	}()
}

// place puts a version that is here in the place of this one. When that goes well this program ends soon after.
func (a *App) place(u *update, r *Release) {
	err := runInstaller(a.file(r), r)
	note("update: %s put in the place of %s: %v", r.Version, Version, err)
	if errors.Is(err, errChanged) || errors.Is(err, os.ErrNotExist) {
		os.Remove(a.file(r))
		u.got.Store(0)
		err = errChanged
	}
	if err == nil {
		if a.Replaced != nil {
			a.Replaced()
		}
		pause(a.root, 2*time.Minute)
		err = errors.New("the new version did not take over. Try again")
	}
	a.set(func() { u.placing, u.trouble = false, capital(err.Error())+"." })
}

// StopFetch ends the download.
func (a *App) StopFetch() {
	a.set(func() {
		if a.update.end != nil {
			a.update.end()
			a.update.end = nil
		}
	})
}

func (a *App) fetch(ctx context.Context, u *update, r *Release) error {
	t0 := time.Now()
	a.mu.Lock()
	online := a.online()
	a.mu.Unlock()
	if !online {
		return errOffline
	}
	// Only what GitHub has said in this run counts, because on Windows the file gets an administrator's rights.
	a.mu.Lock()
	facts := u.facts
	a.mu.Unlock()
	if facts != nil {
		*r = *facts
	} else if err := a.describe(ctx, r); err != nil {
		return err
	}
	if !a.learn(r) {
		return context.Canceled
	}
	file := a.file(r)
	part := file + ".part"
	if check(file, r.Hash) == nil { // stopped when all of it was here already
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return errDisk
	}
	for fails := 0; sizeOf(part) != r.Size; {
		had := sizeOf(part)
		err := a.piece(ctx, u, r, part)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errDisk) {
			return err
		}
		if sizeOf(part) > had {
			fails = 0
		}
		if err != nil {
			if fails++; fails > 6 {
				note("update: %d of %d bytes are here: %v", sizeOf(part), r.Size, why(err))
				return errors.New("the download broke off. What is here already stays")
			}
			pause(ctx, time.Duration(2*fails)*time.Second)
		}
	}
	if err := check(part, r.Hash); err != nil {
		os.Remove(part)
		r.Hash = "" // it may have been put there anew: next time GitHub is asked for it again
		a.learn(r)
		a.set(func() { u.facts = nil })
		u.got.Store(0)
		return err
	}
	for tries := 0; os.Rename(part, file) != nil; tries++ {
		if pause(ctx, 500*time.Millisecond); tries > 20 || ctx.Err() != nil {
			return errDisk // a virus scanner may hold a new program for some seconds, but not for ever
		}
	}
	note("update: %s is here and is what GitHub has, %.0f s", r.Version, time.Since(t0).Seconds())
	return nil
}

// piece asks for what is missing of the file and writes it behind the rest, until all of it is here or the connection breaks.
func (a *App) piece(whole context.Context, u *update, r *Release, part string) error {
	ctx, cancel := context.WithCancel(whole)
	defer cancel()
	silent := time.AfterFunc(30*time.Second, cancel) // a line can die without a word
	defer silent.Stop()
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errDisk
	}
	defer f.Close()
	at := sizeOf(part)
	if at > r.Size {
		at = 0
	}
	c, err := a.github(0, false)
	if err != nil {
		return err
	}
	res, err := ask(ctx, c, askedAt+"/download/v"+r.Version+"/"+installer, fmt.Sprintf("bytes=%d-", at))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", at)) {
		at = 0 // it sends the whole file
	}
	if res.StatusCode == 416 { // there is more here than there
		f.Truncate(0)
	}
	if res.StatusCode != 200 && res.StatusCode != 206 {
		return fmt.Errorf("answer %d", res.StatusCode)
	}
	if f.Truncate(at) != nil {
		return errDisk
	}
	buf := make([]byte, 64<<10)
	for body := io.LimitReader(res.Body, r.Size-at); at < r.Size; {
		n, err := body.Read(buf)
		if n > 0 {
			silent.Reset(30 * time.Second)
			if _, err := f.WriteAt(buf[:n], at); err != nil {
				return errDisk
			}
			at += int64(n)
			u.got.Store(at)
		}
		if err != nil && at < r.Size {
			return err
		}
	}
	return nil
}
