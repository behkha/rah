package engine

import (
	"bufio"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed iran.tsv
var iranTable string

type ipRange struct {
	from, to uint32
	asn      int
}

var operators = sync.OnceValues(func() ([]ipRange, map[int]string) {
	var ranges []ipRange
	names := map[int]string{}
	inNames := false
	for _, line := range strings.Split(iranTable, "\n") {
		line = strings.TrimSuffix(line, "\r") // git may put them there on Windows: up to 1.5.0 no operator had a number or a name in the build from there
		if strings.HasPrefix(line, "#") {
			inNames = inNames || line == "#names"
			continue
		}
		f := strings.Split(line, "\t")
		if inNames && len(f) == 2 {
			n, _ := strconv.Atoi(f[0])
			names[n] = f[1]
		} else if len(f) == 3 {
			a, _ := strconv.ParseUint(f[0], 16, 32)
			b, _ := strconv.ParseUint(f[1], 16, 32)
			n, _ := strconv.Atoi(f[2])
			ranges = append(ranges, ipRange{uint32(a), uint32(b), n})
		}
	}
	return ranges, names
})

// iranianRanges lists every Iranian range as prefixes, for sites that must not go through the tunnel.
func iranianRanges() []string {
	ranges, _ := operators()
	var out []string
	for _, r := range ranges {
		for from, to := uint64(r.from), uint64(r.to); from <= to; {
			size := uint64(1)
			bits := 32
			for from&(size*2-1) == 0 && from+size*2-1 <= to && bits > 0 {
				size, bits = size*2, bits-1
			}
			out = append(out, fmt.Sprintf("%s/%d", u32addr(uint32(from)), bits))
			from += size
		}
	}
	return out
}

func u32addr(v uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return netip.AddrFrom4(b)
}

type brand struct{ name, color string }

// The colours are the operators' own, read from their websites on 2026-12-23. Asiatech's and Mokhaberat's sites did
// not answer; those two are chosen here.
var brands = map[int]brand{
	44244: {"Irancell", "#FFCB05"}, 197207: {"Hamrah-e Aval", "#0095DA"}, 57218: {"RighTel", "#993366"},
	43754: {"Asiatech", "#F47B20"}, 50810: {"Mobinnet", "#A3C426"}, 47330: {"Mobinnet", "#A3C426"},
	209596: {"Samantel", "#FC4F00"}, 58224: {"Mokhaberat", "#2AA7A1"},
	12880: {"Mokhaberat", "#2AA7A1"}, 31549: {"Shatel", "#002A63"}, 16322: {"ParsOnline", "#D64550"},
	60976: {"ParsOnline", "#D64550"}, 56402: {"HiWeb", "#E0457B"}, 49100: {"Pishgaman", "#5B8DEF"},
	39501: {"Sabanet", "#7FB069"}, 42337: {"Respina", "#6C8EAD"}, 25184: {"Afranet", "#C98BDB"},
	41881: {"Fanava", "#4FB0C6"}, 24631: {"Fanap Telecom", "#8C7AE6"}, 206065: {"Fanap Telecom", "#8C7AE6"},
}

var spareColors = []string{"#E58F65", "#6FA8DC", "#B4A7D6", "#8FC1A9", "#E6B566", "#D98BA5", "#7DB9B6", "#A9B665"}

// Identity says which operator a public address belongs to.
type Identity struct {
	Key     string `json:"key"` // stable name for saved results: "as43754", or the country abroad
	Name    string `json:"name"`
	Color   string `json:"color"`
	IP      string `json:"ip"`
	Country string `json:"country"`
}

// cutOff stands for a line on which Cloudflare, which says whose it is, does not answer. What gets through there is remembered as well.
var cutOff = Identity{Key: "cut", Name: "Cut-off network", Color: spareColors[1]}

// iranian says whether it is an operator in Iran. The key of a network in American Samoa starts with "as-".
func (id Identity) iranian() bool {
	return strings.HasPrefix(id.Key, "as") && !strings.HasPrefix(id.Key, "as-")
}

// Operator names the one an address belongs to.
func Operator(ip string) string { return identify(ip, "").Name }

func identify(ip, country string) Identity {
	id := Identity{IP: ip, Country: country}
	if a, err := netip.ParseAddr(ip); err == nil && a.Is4() {
		b := a.As4()
		v := binary.BigEndian.Uint32(b[:])
		ranges, names := operators()
		i := sort.Search(len(ranges), func(i int) bool { return ranges[i].to >= v })
		if i < len(ranges) && ranges[i].from <= v {
			asn := ranges[i].asn
			id.Key = "as" + strconv.Itoa(asn)
			if br, ok := brands[asn]; ok {
				id.Name, id.Color = br.name, br.color
			} else {
				id.Name = tidyName(names[asn])
			}
		} else {
			// Abroad the operator is not in the table; the /16 keeps two networks in one country apart.
			id.Key = fmt.Sprintf("%s-%d.%d", strings.ToLower(country), b[0], b[1])
			id.Name = first(countryNames[country], country, "Unknown network")
		}
	} else {
		id.Key, id.Name = strings.ToLower(first(country, "unknown"))+"-v6", first(countryNames[country], country, "Unknown network")
	}
	if id.Color == "" {
		h := fnv.New32a()
		h.Write([]byte(id.Key))
		id.Color = spareColors[h.Sum32()%uint32(len(spareColors))]
	}
	return id
}

var countryNames = map[string]string{"TR": "Turkey", "AE": "Emirates", "DE": "Germany", "NL": "Netherlands", "US": "United States",
	"GB": "United Kingdom", "FR": "France", "AM": "Armenia", "GE": "Georgia", "IQ": "Iraq", "QA": "Qatar", "OM": "Oman",
	"IT": "Italy", "ES": "Spain", "AT": "Austria", "CA": "Canada", "SE": "Sweden", "FI": "Finland", "IR": "Iran",
	"AU": "Australia", "AZ": "Azerbaijan", "BE": "Belgium", "BG": "Bulgaria", "BH": "Bahrain", "BR": "Brazil", "CH": "Switzerland",
	"CY": "Cyprus", "CZ": "Czechia", "DK": "Denmark", "EE": "Estonia", "GR": "Greece", "HK": "Hong Kong", "HU": "Hungary", "IE": "Ireland",
	"IL": "Israel", "IN": "India", "IS": "Iceland", "JP": "Japan", "KR": "Korea", "KW": "Kuwait", "KZ": "Kazakhstan", "LT": "Lithuania",
	"LU": "Luxembourg", "LV": "Latvia", "MD": "Moldova", "NO": "Norway", "PL": "Poland", "PT": "Portugal", "RO": "Romania", "RS": "Serbia",
	"RU": "Russia", "SA": "Saudi Arabia", "SG": "Singapore", "SK": "Slovakia", "TW": "Taiwan", "UA": "Ukraine", "ZA": "South Africa"}

const unnamedOperator = "Unknown operator"

// tidyName turns a registry line such as "RESPINA-AS Respina Networks & Beyond PJSC" into a short name.
func tidyName(d string) string {
	words := strings.Fields(strings.ReplaceAll(d, `"`, ""))
	if len(words) > 1 && (strings.Contains(words[0], "-") || strings.ToUpper(words[0]) == words[0] || strings.ToLower(words[0]) == words[0]) {
		words = words[1:]
	}
	if len(words) > 2 {
		words = words[:2]
	}
	return first(strings.Trim(strings.Join(words, " "), ",. "), unnamedOperator)
}

// Reach says how far the plain line gets.
type Reach int

const (
	ReachNone  Reach = iota // nothing answers
	ReachLocal              // only addresses inside Iran answer
	ReachWorld
)

// Look asks the plain line for its public address, without the local DNS and without any VPN that is on.
func (l Line) Look(whole context.Context) (Identity, Reach) {
	ctx, cancel := context.WithTimeout(whole, 9*time.Second)
	defer cancel()
	type answer struct{ ip, loc string }
	edges := append(slices.Clone(knownEdges), openEdges()...)
	found := make(chan answer, 2*len(edges)+8)
	var wg sync.WaitGroup
	wg.Go(func() { // none of those: some others may be open
		if pause(ctx, 2500*time.Millisecond); ctx.Err() != nil {
			return
		}
		for _, edge := range lookAround(ctx, l, 8) {
			wg.Go(func() {
				if ip, loc := trace(ctx, l.Dial, edge, true); ip != "" {
					select {
					case found <- answer{ip, loc}:
					default:
					}
				}
			})
		}
	})
	for _, edge := range edges {
		for _, secure := range []bool{true, false} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if !secure { // plain HTTP only when TLS gives nothing soon
					select {
					case <-ctx.Done():
						return
					case <-time.After(1500 * time.Millisecond):
					}
				}
				if ip, loc := trace(ctx, l.Dial, edge, secure); ip != "" {
					found <- answer{ip, loc}
				}
			}()
		}
	}
	go func() { wg.Wait(); close(found) }()
	// Some operators send a few of these addresses out through a relay abroad (seen on Asiatech: Germany), so an
	// Iranian answer settles it at once and others wait a moment for one.
	votes := map[answer]int{}
	var best answer
	var patience <-chan time.Time
collect:
	for {
		select {
		case a, ok := <-found:
			if !ok {
				break collect
			}
			if a.loc == "IR" {
				return identify(a.ip, a.loc), ReachWorld
			}
			if votes[a]++; votes[a] > votes[best] {
				best = a
			}
			if patience == nil {
				patience = time.After(1200 * time.Millisecond)
			}
		case <-patience:
			break collect
		}
	}
	if best.ip != "" {
		return identify(best.ip, best.loc), ReachWorld
	}
	// Large Iranian resolvers, by address. They answer when only the country's own network is up.
	lctx, stop := context.WithTimeout(whole, 4*time.Second)
	defer stop()
	local := make(chan bool, 3)
	for _, a := range []string{"217.218.155.155:53", "217.218.127.127:53", "5.200.200.200:53"} {
		go func() {
			c, err := l.Dial(lctx, "tcp", a)
			if err == nil {
				c.Close()
			}
			local <- err == nil
		}()
	}
	for range 3 {
		if <-local {
			return Identity{}, ReachLocal
		}
	}
	return Identity{}, ReachNone
}

// trace asks Cloudflare at one of its addresses where a connection over dial comes from.
func trace(ctx context.Context, dial dialFunc, edge string, secure bool) (ip, loc string) {
	const host = "www.cloudflare.com"
	port := map[bool]string{true: ":443", false: ":80"}[secure]
	conn, err := dial(ctx, "tcp", edge+port)
	if err != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var rw io.ReadWriter = conn
	if secure {
		t := tls.Client(conn, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
		if t.HandshakeContext(ctx) != nil {
			return
		}
		rw = t
	}
	req, _ := http.NewRequest("GET", "http://"+host+"/cdn-cgi/trace", nil)
	req.Header.Set("User-Agent", browserUA)
	req.Close = true
	if req.Write(rw) != nil {
		return
	}
	res, err := http.ReadResponse(bufio.NewReader(rw), req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	for _, line := range strings.Split(string(body), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "ip":
			ip = v
		case "loc":
			loc = v
		}
	}
	if _, err := netip.ParseAddr(ip); err != nil {
		return "", ""
	}
	return
}
