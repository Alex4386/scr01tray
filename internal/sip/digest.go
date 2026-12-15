package sip

import (
	"container/list"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Realm is the registrar's digest realm.
const Realm = "scr01tray"

// Digest algorithms.
const (
	MD5    = "MD5"
	SHA256 = "SHA-256"
)

// nonceLife is how long a nonce is good for; older ones answer stale=true.
const nonceLife = 5 * time.Minute

// HA1 is H(username:realm:password), for each algorithm: what the companion keeps
// instead of the password.
type HA1 struct {
	MD5    string
	SHA256 string
}

// ComputeHA1 hashes a password for both algorithms.
func ComputeHA1(username, realm, password string) HA1 {
	text := username + ":" + realm + ":" + password
	return HA1{MD5: hexHash(md5.New(), text), SHA256: hexHash(sha256.New(), text)}
}

func hexHash(h hash.Hash, text string) string {
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

func newHash(algorithm string) hash.Hash {
	if strings.EqualFold(algorithm, SHA256) {
		return sha256.New()
	}
	return md5.New()
}

// Verdict is how a request's credentials came out.
type Verdict int

const (
	// Missing: no credentials for our realm. Challenge; not a failure.
	Missing Verdict = iota
	// Stale: a good response to an old nonce. Challenge with stale=true; not a failure.
	Stale
	// Failed: wrong user or wrong password, alike.
	Failed
	// OK: authenticated.
	OK
)

// Digest is the server side of digest authentication (RFC 7616, qop=auth).
type Digest struct {
	key []byte
	now func() time.Time

	mu    sync.Mutex
	nc    map[string]*list.Element
	order *list.List
}

type ncEntry struct {
	nonce string
	nc    uint64
}

// ncMax is how many nonces' counts are kept.
const ncMax = 1024

// NewDigest has a random key: nonces do not survive a restart.
func NewDigest() *Digest {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &Digest{key: key, now: time.Now, nc: map[string]*list.Element{}, order: list.New()}
}

// SetClock is for tests.
func (d *Digest) SetClock(now func() time.Time) { d.now = now }

// nonce is the time, 8 random bytes (each challenge its own nonce, so a client's
// nc=1 on a fresh challenge is never a replay) and an HMAC over both and the source.
func (d *Digest) nonce(at time.Time, source string) string {
	b := make([]byte, 16, 32)
	binary.BigEndian.PutUint64(b, uint64(at.Unix()))
	_, _ = rand.Read(b[8:16])
	return d.seal(b, source)
}

func (d *Digest) seal(b []byte, source string) string {
	mac := hmac.New(sha256.New, d.key)
	mac.Write(b[:16])
	mac.Write([]byte(source))
	b = append(b[:16:16], mac.Sum(nil)[:16]...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// checkNonce: the nonce is ours for this source; stale when old.
func (d *Digest) checkNonce(nonce, source string) (ok, stale bool) {
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(raw) != 32 {
		return false, false
	}
	at := time.Unix(int64(binary.BigEndian.Uint64(raw)), 0)
	if subtle.ConstantTimeCompare([]byte(d.seal(raw, source)), []byte(nonce)) != 1 {
		return false, false
	}
	age := d.now().Sub(at)
	return true, age > nonceLife || age < -time.Minute
}

// Challenges are WWW-Authenticate values: SHA-256 first, then MD5.
func (d *Digest) Challenges(source string, stale bool) []string {
	nonce := d.nonce(d.now(), source)
	extra := ""
	if stale {
		extra = ", stale=true"
	}
	var out []string
	for _, alg := range []string{SHA256, MD5} {
		out = append(out, fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=%s, qop="auth"%s`, Realm, nonce, alg, extra))
	}
	return out
}

// Credentials are the params of an Authorization header.
type Credentials map[string]string

// ParseCredentials reads `Digest k=v, k="v"`; nil when not Digest.
func ParseCredentials(value string) Credentials {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(value), " ")
	if !strings.EqualFold(scheme, "Digest") {
		return nil
	}
	c := Credentials{}
	for _, part := range SplitList(rest) {
		name, v, ok := strings.Cut(part, "=")
		if !ok || len(c) >= maxParams {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
		}
		c[strings.ToLower(strings.TrimSpace(name))] = v
	}
	return c
}

// Verify checks a request's Authorization for our realm. lookup gives the stored
// HA1s for a user name (false: unknown user). The user name comes back for OK.
func (d *Digest) Verify(request *Message, source string, lookup func(username string) (HA1, bool)) (Verdict, string) {
	var creds Credentials
	for _, value := range request.Values("Authorization") {
		if c := ParseCredentials(value); c != nil && c["realm"] == Realm {
			creds = c
			break
		}
	}
	if creds == nil {
		return Missing, ""
	}
	username, nonce, response := creds["username"], creds["nonce"], creds["response"]
	alg := creds["algorithm"]
	if alg == "" {
		alg = MD5
	}
	if !strings.EqualFold(alg, MD5) && !strings.EqualFold(alg, SHA256) {
		return Failed, ""
	}
	ours, stale := d.checkNonce(nonce, source)
	if !ours {
		// Not our nonce (a restart, another source): challenge again, no failure.
		return Missing, ""
	}
	if creds["qop"] != "auth" || creds["cnonce"] == "" || creds["uri"] == "" {
		return Failed, ""
	}
	// The digest covers its uri parameter, not the Request-URI: they must be the same
	// (RFC 3261 22.4), or a captured INVITE could be sent on to another number.
	if !sameRequestURI(creds["uri"], request.RequestURI) {
		return Failed, ""
	}
	nc, err := strconv.ParseUint(creds["nc"], 16, 64)
	if err != nil || nc == 0 {
		return Failed, ""
	}
	ha1s, known := lookup(username)
	ha1 := ha1s.MD5
	if strings.EqualFold(alg, SHA256) {
		ha1 = ha1s.SHA256
	}
	if !known {
		// Same work as a known user, same answer.
		ha1 = strings.Repeat("0", len(hexHash(newHash(alg), "")))
	}
	want := DigestResponse(alg, ha1, nonce, creds["nc"], creds["cnonce"], "auth", request.Method, creds["uri"])
	if subtle.ConstantTimeCompare([]byte(want), []byte(strings.ToLower(response))) != 1 || !known {
		return Failed, ""
	}
	if stale {
		return Stale, ""
	}
	if !d.useNC(nonce, nc) {
		// A replayed count: ask again rather than count it against the source.
		return Stale, ""
	}
	return OK, username
}

// sameRequestURI compares a digest uri with the Request-URI: the same string, or
// the same scheme, user, host, port and parameters.
func sameRequestURI(digestURI, requestURI string) bool {
	if strings.TrimSpace(digestURI) == strings.TrimSpace(requestURI) {
		return true
	}
	a, err := ParseURI(digestURI)
	if err != nil {
		return false
	}
	b, err := ParseURI(requestURI)
	if err != nil {
		return false
	}
	if a.Scheme != b.Scheme || a.User != b.User || !strings.EqualFold(a.Host, b.Host) || a.Port != b.Port || len(a.Params) != len(b.Params) {
		return false
	}
	for k, v := range a.Params {
		if w, ok := b.Params[k]; !ok || !strings.EqualFold(v, w) {
			return false
		}
	}
	return true
}

// useNC records nc for nonce; false when it is not above the last one.
func (d *Digest) useNC(nonce string, nc uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.nc[nonce]; ok {
		entry := e.Value.(*ncEntry)
		if nc <= entry.nc {
			return false
		}
		entry.nc = nc
		d.order.MoveToFront(e)
		return true
	}
	d.nc[nonce] = d.order.PushFront(&ncEntry{nonce: nonce, nc: nc})
	for d.order.Len() > ncMax {
		last := d.order.Back()
		d.order.Remove(last)
		delete(d.nc, last.Value.(*ncEntry).nonce)
	}
	return true
}

// DigestResponse is RFC 7616's response value; qop "" is RFC 2069's form.
func DigestResponse(algorithm, ha1, nonce, nc, cnonce, qop, method, uri string) string {
	ha2 := hexHash(newHash(algorithm), method+":"+uri)
	if qop == "" {
		return hexHash(newHash(algorithm), ha1+":"+nonce+":"+ha2)
	}
	return hexHash(newHash(algorithm), ha1+":"+nonce+":"+nc+":"+cnonce+":"+qop+":"+ha2)
}

// Challenge is a WWW-Authenticate or Proxy-Authenticate from a server we register to.
type Challenge struct {
	Realm, Nonce, Opaque, Algorithm, QOP string
	Stale                                bool
}

// ParseChallenge reads a Digest challenge; false when it is not one we can answer.
func ParseChallenge(value string) (Challenge, bool) {
	c := ParseCredentials(value)
	if c == nil || c["nonce"] == "" {
		return Challenge{}, false
	}
	ch := Challenge{Realm: c["realm"], Nonce: c["nonce"], Opaque: c["opaque"], Algorithm: c["algorithm"],
		Stale: strings.EqualFold(c["stale"], "true")}
	if ch.Algorithm == "" {
		ch.Algorithm = MD5
	}
	if !strings.EqualFold(ch.Algorithm, MD5) && !strings.EqualFold(ch.Algorithm, SHA256) {
		return Challenge{}, false
	}
	for _, q := range strings.Split(c["qop"], ",") {
		if strings.TrimSpace(q) == "auth" {
			ch.QOP = "auth"
		}
	}
	if c["qop"] != "" && ch.QOP == "" {
		return Challenge{}, false
	}
	return ch, true
}

// Authorization answers a challenge (client side, for the trunk). nc counts from 1.
func (ch Challenge) Authorization(method, uri, username, password string, nc int) string {
	ha1 := hexHash(newHash(ch.Algorithm), username+":"+ch.Realm+":"+password)
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }
	parts := []string{
		"username=" + quote(username), "realm=" + quote(ch.Realm), "nonce=" + quote(ch.Nonce),
		"uri=" + quote(uri),
	}
	var response string
	if ch.QOP == "auth" {
		cnonce := RandomToken(8)
		count := fmt.Sprintf("%08x", nc)
		response = DigestResponse(ch.Algorithm, ha1, ch.Nonce, count, cnonce, "auth", method, uri)
		parts = append(parts, "response="+quote(response), "algorithm="+ch.Algorithm, "cnonce="+quote(cnonce),
			"qop=auth", "nc="+count)
	} else {
		response = DigestResponse(ch.Algorithm, ha1, ch.Nonce, "", "", "", method, uri)
		parts = append(parts, "response="+quote(response), "algorithm="+ch.Algorithm)
	}
	if ch.Opaque != "" {
		parts = append(parts, "opaque="+quote(ch.Opaque))
	}
	return "Digest " + strings.Join(parts, ", ")
}
