package main

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Category is how a string value is anonymized.
type Category int

const (
	Keep       Category = iota // value kept (vendor text, interface names); still scrubbed
	Secret                     // credentials: replaced by Redacted
	Hostname                   // device names and DNS names
	Text                       // free text: descriptions, locations, contacts
	Serial                     // serial numbers and asset IDs
	MAC                        // MAC addresses in any notation
	Auto                       // IP, MAC or hostname, decided by the value
	Coordinate                 // latitude/longitude: replaced by null
	VLANName                   // VLAN names: generic names are kept
	IfName                     // interface names: kept if they follow a vendor pattern
)

// Redacted replaces every secret value.
const Redacted = "[REDIGIDO]"

// Rules maps a JSON key to its category. Keys missing from the map are Keep.
type Rules map[string]Category

// Anonymizer replaces sensitive values with fictitious ones, consistently
// across every file processed by the same instance: the same real IP, MAC,
// name or serial always becomes the same fictitious value.
type Anonymizer struct {
	nets     map[[3]byte][3]byte // real /24 -> fictitious /24
	v6       map[netip.Addr]netip.Addr
	macs     map[string][6]byte // real MAC (12 lowercase hex digits) -> fake
	names    map[string]string  // normalized real name -> fictitious base name
	texts    map[string]string  // category|real text -> fictitious text
	serials  map[string]string
	original map[string]bool           // real IPs, MACs, names and serials replaced (strict leak scan)
	freeText map[string]bool           // real free text replaced (leaks are only warnings)
	ifNames  map[string]bool           // interface names seen (lowercase), see Learn
	ifMapped map[string]string         // free-form interface name -> if-N
	ipLeak   map[string]*regexp.Regexp // compiled once per real IP (Leaks)
}

// New returns an empty Anonymizer.
func New() *Anonymizer {
	return &Anonymizer{
		nets:     map[[3]byte][3]byte{},
		v6:       map[netip.Addr]netip.Addr{},
		macs:     map[string][6]byte{},
		names:    map[string]string{},
		texts:    map[string]string{},
		serials:  map[string]string{},
		original: map[string]bool{},
		freeText: map[string]bool{},
		ifNames:  map[string]bool{},
		ifMapped: map[string]string{},
		ipLeak:   map[string]*regexp.Regexp{},
	}
}

// interfaceKeys hold interface names (category IfName unless a rule says
// otherwise).
var interfaceKeys = map[string]bool{"ifName": true, "ifDescr": true, "port": true, "descr": true, "remote_port": true}

// vendorIfName matches interface names made of a type and a numbering, as
// vendors generate them: GigabitEthernet0/0/1, 100GE0/0/1, Eth-Trunk1.100,
// gpon_1/2/1, gigabit-ethernet-1/1/8, ether1, SW_XG-0/6 or a bare ifIndex.
// Anything else (MikroTik and others accept free names) may carry customer
// or site names and becomes if-N.
var vendorIfName = regexp.MustCompile(`^(?i)(\d+|\d*[a-z][a-z_+-]* ?\d[\d/.:_-]*|lo|bridge|null0)$`)

// Learn records the interface names found in v. A free text equal to one of
// them (an ifAlias left at the interface name, a common default) carries no
// information and is kept, so tests still see realistic descriptions.
func (a *Anonymizer) Learn(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok && interfaceKeys[k] && vendorIfName.MatchString(s) {
				a.ifNames[strings.ToLower(s)] = true
			}
			a.Learn(e)
		}
	case []any:
		for _, e := range x {
			a.Learn(e)
		}
	}
}

// fakeNets are the fictitious /24 networks, in order of use: the three
// documentation networks (RFC 5737) and then the benchmark range 198.18.0.0/15.
func fakeNet(i int) [3]byte {
	switch i {
	case 0:
		return [3]byte{192, 0, 2}
	case 1:
		return [3]byte{198, 51, 100}
	case 2:
		return [3]byte{203, 0, 113}
	}
	i -= 3
	if i >= 512 {
		panic("anonymize: mais de 515 redes /24 distintas; amplie as faixas fictícias")
	}
	return [3]byte{198, lowByte(18 + i/256), lowByte(i)}
}

// lowByte returns the least significant byte of n (intentional truncation).
func lowByte(n int) byte {
	return byte(n & 0xff) //nolint:gosec // truncação intencional
}

// FakeIPv4 reports whether a is in one of the ranges used by the anonymizer.
func FakeIPv4(a netip.Addr) bool {
	for _, p := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "198.18.0.0/15"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return true
		}
	}
	return false
}

// KeptIPv4 reports whether a carries no information and is kept as is:
// unspecified, loopback, broadcast, multicast and netmasks.
func KeptIPv4(a netip.Addr) bool {
	if a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return true
	}
	b := a.As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	return v != 0 && (^v+1)&^v == 0 // contiguous ones from the left: a netmask
}

func (a *Anonymizer) mapAddr(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is4() {
		if KeptIPv4(ip) || FakeIPv4(ip) {
			return ip
		}
		b := ip.As4()
		key := [3]byte{b[0], b[1], b[2]}
		n, ok := a.nets[key]
		if !ok {
			n = fakeNet(len(a.nets))
			a.nets[key] = n
		}
		a.original[ip.String()] = true
		return netip.AddrFrom4([4]byte{n[0], n[1], n[2], b[3]})
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() {
		return ip
	}
	f, ok := a.v6[ip]
	if !ok {
		n := len(a.v6) + 1
		f = netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 14: lowByte(n >> 8), 15: lowByte(n)})
		a.v6[ip] = f
	}
	a.original[ip.String()] = true
	return f
}

var (
	ipv4InText = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	macColon   = regexp.MustCompile(`^(?i)[0-9a-f]{2}([:-])[0-9a-f]{2}(?:[:-][0-9a-f]{2}){4}$`)
	macDotted  = regexp.MustCompile(`^(?i)[0-9a-f]{4}([.-])[0-9a-f]{4}[.-][0-9a-f]{4}$`)
	macPlain   = regexp.MustCompile(`^(?i)[0-9a-f]{12}$`)
	macInText  = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b`)
	hexToken   = regexp.MustCompile(`(?i)[0-9a-f:][0-9a-f:.\-]{5,}[0-9a-f]`)
	genericVLN = regexp.MustCompile(`^(?i)(default|vlan ?\d+|\d+)$`)
)

// ip maps a value that is entirely an IP or a prefix. ok is false otherwise.
func (a *Anonymizer) ip(s string) (string, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return netip.PrefixFrom(a.mapAddr(p.Addr()), p.Bits()).String(), true
	}
	if ip, err := netip.ParseAddr(s); err == nil {
		return a.mapAddr(ip).String(), true
	}
	return "", false
}

// mac maps a MAC in colon, dash, dotted or plain notation, keeping the
// notation and the letter case. ok is false if s is not a MAC.
func (a *Anonymizer) mac(s string, plainOK bool) (string, bool) {
	var sep string
	var group int
	switch {
	case macColon.MatchString(s):
		sep, group = macColon.FindStringSubmatch(s)[1], 2
	case macDotted.MatchString(s):
		sep, group = macDotted.FindStringSubmatch(s)[1], 4
	case plainOK && macPlain.MatchString(s):
		group = 12
	default:
		return "", false
	}
	hex := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(s))
	f, ok := a.macs[hex]
	if !ok {
		n := len(a.macs) + 1
		f = [6]byte{0x02, 0x00, 0x00, lowByte(n >> 16), lowByte(n >> 8), lowByte(n)}
		a.macs[hex] = f
	}
	a.original[hex] = true
	out := fmt.Sprintf("%02x%02x%02x%02x%02x%02x", f[0], f[1], f[2], f[3], f[4], f[5])
	var parts []string
	for i := 0; i < 12; i += group {
		parts = append(parts, out[i:i+group])
	}
	res := strings.Join(parts, sep)
	if s == strings.ToUpper(s) {
		res = strings.ToUpper(res)
	}
	return res, true
}

// hostname maps a device or DNS name. The comparison ignores case and the
// domain, as the Palantir does (desenvolvimento.md, 4.4), so the same device
// keeps the same fictitious name in every source.
func (a *Anonymizer) hostname(s string) string {
	base, domain, hasDomain := strings.Cut(s, ".")
	key := strings.ToUpper(base)
	if vendorDefault[key] && !hasDomain {
		return s
	}
	f, ok := a.names[key]
	if !ok {
		f = fmt.Sprintf("DEV-%02d", len(a.names)+1)
		a.names[key] = f
	}
	a.original[base] = true
	if hasDomain {
		a.original[domain] = true
	}
	if base == strings.ToLower(base) {
		f = strings.ToLower(f)
	}
	if hasDomain {
		return f + ".exemplo.net"
	}
	return f
}

func (a *Anonymizer) text(prefix, s string) string {
	key := prefix + "|" + s
	f, ok := a.texts[key]
	if !ok {
		n := 1
		for k := range a.texts {
			if strings.HasPrefix(k, prefix+"|") {
				n++
			}
		}
		f = fmt.Sprintf("%s-%d", prefix, n)
		a.texts[key] = f
	}
	a.freeText[s] = true
	return f
}

func (a *Anonymizer) serial(s string) string {
	f, ok := a.serials[s]
	if !ok {
		f = fmt.Sprintf("SN%08d", len(a.serials)+1)
		a.serials[s] = f
	}
	a.original[s] = true
	return f
}

// String anonymizes one string value according to its category.
func (a *Anonymizer) String(c Category, s string) any {
	if strings.TrimSpace(s) == "" {
		return s
	}
	switch c {
	case Secret:
		return Redacted
	case Coordinate:
		return nil
	case Serial:
		return a.serial(s)
	case IfName:
		if vendorIfName.MatchString(s) {
			return s
		}
		f, ok := a.ifMapped[s]
		if !ok {
			f = fmt.Sprintf("if-%d", len(a.ifMapped)+1)
			a.ifMapped[s] = f
		}
		a.original[s] = true
		return f
	case Text:
		if a.ifNames[strings.ToLower(s)] {
			return s
		}
		return a.text("texto", s)
	case VLANName:
		if genericVLN.MatchString(s) {
			return s
		}
		return a.text("vlan", s)
	case MAC:
		if m, ok := a.mac(s, true); ok {
			return m
		}
		return a.text("mac", s)
	case Hostname, Auto:
		if v, ok := a.ip(s); ok {
			return v
		}
		if m, ok := a.mac(s, false); ok {
			return m
		}
		if c == Auto && macPlain.MatchString(s) {
			m, _ := a.mac(s, true)
			return m
		}
		return a.hostname(s)
	}
	if v, ok := a.ip(s); ok {
		return v
	}
	if m, ok := a.mac(s, false); ok {
		return m
	}
	return a.inText(s)
}

// inText replaces IPs and colon MACs that appear inside a longer text.
func (a *Anonymizer) inText(s string) string {
	s = replaceIPv4InText(s, func(ip netip.Addr) string { return a.mapAddr(ip).String() })
	// IPv6 e MACs em notação com hífen ou ponto, dentro de textos livres.
	s = hexToken.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Contains(m, ":") {
			if ip, err := netip.ParseAddr(m); err == nil && ip.Is6() {
				return a.mapAddr(ip).String()
			}
		}
		if r, ok := a.mac(m, false); ok {
			return r
		}
		return m
	})
	return macInText.ReplaceAllStringFunc(s, func(m string) string {
		r, _ := a.mac(m, false)
		return r
	})
}

// replaceIPv4InText troca os IPv4 dentro de s, ignorando os que fazem parte
// de uma sequência maior com pontos (OIDs como .1.3.6.1.4.1.2011).
func replaceIPv4InText(s string, f func(netip.Addr) string) string {
	var b strings.Builder
	last := 0
	for _, loc := range ipv4InText.FindAllStringIndex(s, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && s[start-1] == '.' || end < len(s)-1 && s[end] == '.' && s[end+1] >= '0' && s[end+1] <= '9' {
			continue
		}
		ip, err := netip.ParseAddr(s[start:end])
		if err != nil {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(f(ip))
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// Walk anonymizes a decoded JSON value (from a decoder with UseNumber).
// Object keys that are IPs or MACs are mapped too.
func (a *Anonymizer) Walk(v any, rules Rules) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys) // deterministic numbering
		for _, k := range keys {
			nk := k
			if m, ok := a.ip(k); ok {
				nk = m
			} else if m, ok := a.mac(k, false); ok {
				nk = m
			}
			c := rules[k]
			if c == Keep && interfaceKeys[k] {
				c = IfName
			}
			out[nk] = a.value(c, x[k], rules)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = a.Walk(e, rules)
		}
		return out
	case string:
		return a.String(Keep, x)
	}
	return v
}

func (a *Anonymizer) value(c Category, v any, rules Rules) any {
	switch x := v.(type) {
	case string:
		return a.String(c, x)
	case []any:
		if c == Keep {
			return a.Walk(x, rules)
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = a.value(c, e, rules)
		}
		return out
	case map[string]any:
		return a.Walk(x, rules)
	default:
		if c == Secret && v != nil {
			return Redacted
		}
		if c == Coordinate {
			return nil
		}
		if c == Serial && v != nil {
			return a.serial(fmt.Sprint(v))
		}
		return v
	}
}

// Scrub replaces, inside every string of v, any real name or serial already
// replaced elsewhere (a name that also appears in a sysDescr, for example).
// Free text is not scrubbed: a description equal to an interface name would
// rewrite the interface name. Values shorter than minScrub are skipped.
func (a *Anonymizer) Scrub(v any) any {
	repl := a.replacer()
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		case string:
			return repl.Replace(x)
		}
		return v
	}
	return walk(v)
}

const minScrub = 4

func (a *Anonymizer) replacer() *strings.Replacer {
	var pairs []string
	for k, f := range a.names {
		if len(k) >= minScrub {
			pairs = append(pairs, k, f, strings.ToLower(k), strings.ToLower(f))
		}
	}
	for k, f := range a.serials {
		if len(k) >= minScrub {
			pairs = append(pairs, k, f)
		}
	}
	for k, f := range a.ifMapped {
		if len(k) >= minScrub {
			pairs = append(pairs, k, f)
		}
	}
	// MACs embedded in other fields (ZTE puts the MAC in entPhysicalMfgDate).
	for k, f := range a.macs {
		hex := fmt.Sprintf("%02x%02x%02x%02x%02x%02x", f[0], f[1], f[2], f[3], f[4], f[5])
		pairs = append(pairs, k, hex, strings.ToUpper(k), strings.ToUpper(hex))
	}
	// Longest first, so a name is not partly replaced by a shorter one.
	type pair struct{ old, new string }
	ps := make([]pair, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		ps = append(ps, pair{pairs[i], pairs[i+1]})
	}
	sort.SliceStable(ps, func(i, j int) bool {
		if len(ps[i].old) != len(ps[j].old) {
			return len(ps[i].old) > len(ps[j].old)
		}
		return ps[i].old < ps[j].old
	})
	flat := make([]string, 0, len(pairs))
	for _, p := range ps {
		flat = append(flat, p.old, p.new)
	}
	return strings.NewReplacer(flat...)
}

// TextLeaks returns the real free texts (at least minTextLeak long) found in
// text. They are warnings for manual review: a description may legitimately
// equal a vendor string kept elsewhere.
func (a *Anonymizer) TextLeaks(text string) []string {
	var out []string
	lower := strings.ToLower(text)
	for o := range a.freeText {
		if len(o) >= minTextLeak && strings.Contains(lower, strings.ToLower(o)) {
			out = append(out, o)
		}
	}
	slices.Sort(out)
	return out
}

const minTextLeak = 6

// vendorDefault are device names that are factory defaults, not information.
var vendorDefault = map[string]bool{"MIKROTIK": true, "HUAWEI": true, "ZTE": true, "DATACOM": true}

// Leaks returns the real IPs, MACs, names and serials (at least minScrub
// long) found in text. IPs are matched as whole words, so 10.0.0.1 does not
// match 10.0.0.10.
func (a *Anonymizer) Leaks(text string) []string {
	var out []string
	lower := strings.ToLower(text)
	for o := range a.original {
		if len(o) < minScrub {
			continue
		}
		if _, err := netip.ParseAddr(o); err == nil {
			re, ok := a.ipLeak[o]
			if !ok {
				re = regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(o) + `($|[^0-9])`)
				a.ipLeak[o] = re
			}
			if re.MatchString(text) {
				out = append(out, o)
			}
			continue
		}
		if macPlain.MatchString(o) {
			if strings.Contains(strings.NewReplacer(":", "", "-", "", ".", "").Replace(lower), o) {
				out = append(out, o)
			}
			continue
		}
		if isNumber(o) {
			// Numeric serials: only a whole JSON string counts as a leak.
			if strings.Contains(text, strconv.Quote(o)) {
				out = append(out, o)
			}
			continue
		}
		if strings.Contains(lower, strings.ToLower(o)) {
			out = append(out, o)
		}
	}
	slices.Sort(out)
	return out
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}
