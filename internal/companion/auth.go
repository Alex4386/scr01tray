//go:build companion

package companion

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/mhs"
	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// Files the companion keeps in its data directory.
const (
	certFile = "companion.crt"
	keyFile  = "companion.key"
	// What remembers the last admin password the SCR01's page accepted: an HMAC of it,
	// with a key made on first use. For when the page cannot check (its screen is on).
	macKeyFile = "password.key"
	macFile    = "password.mac"
)

// identity is the companion's certificate, made on first start and kept: a client
// pins its fingerprint on its first connection, so it must not change.
func identity(dataDir string) (tls.Certificate, string, error) {
	certPath := filepath.Join(dataDir, certFile)
	keyPath := filepath.Join(dataDir, keyFile)
	if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		return cert, pair.Fingerprint(cert.Certificate[0]), nil
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "SCR01 Tray companion"},
		NotBefore:    time.Now().Add(-time.Hour),
		// Pinned, not checked against a CA: the date only has to stay valid.
		NotAfter:    time.Now().AddDate(30, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return cert, pair.Fingerprint(der), nil
}

// Identity returns the fingerprint of the companion's certificate, making it first
// if needed: what pairing hands to the client.
func Identity(dataDir string) (string, error) {
	_, fingerprint, err := identity(dataDir)
	return fingerprint, err
}

// sessions are handed out by SignIn, in memory, several at once: one per signed-in
// device. A restart signs every device out, and they sign in again by themselves.
type sessions struct {
	mu   sync.Mutex
	open map[string]*session // by token
}

type session struct {
	// id names a session to the companion app without showing its token.
	id       string
	name     string
	signedIn time.Time
	lastUsed time.Time
}

// SessionInfo is a signed-in device, for the companion app.
type SessionInfo struct {
	ID       string
	Name     string
	SignedIn time.Time
	LastUsed time.Time
}

const (
	sessionIdle = 24 * time.Hour
	maxSessions = 32
)

func (s *sessions) start(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = map[string]*session{}
	}
	now := time.Now()
	s.expire(now)
	if len(s.open) >= maxSessions {
		// Drop the longest unused.
		var oldest string
		for token, open := range s.open {
			if oldest == "" || open.lastUsed.Before(s.open[oldest].lastUsed) {
				oldest = token
			}
		}
		delete(s.open, oldest)
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "SCR01 Tray"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	token := pair.NewToken()
	s.open[token] = &session{id: pair.NewToken()[:12], name: name, signedIn: now, lastUsed: now}
	return token
}

// use reports whether token is a session, and keeps it open.
func (s *sessions) use(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.expire(now)
	for open, session := range s.open {
		if subtle.ConstantTimeCompare([]byte(open), []byte(token)) == 1 {
			session.lastUsed = now
			return true
		}
	}
	return false
}

func (s *sessions) list() []SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(time.Now())
	list := make([]SessionInfo, 0, len(s.open))
	for _, open := range s.open {
		list = append(list, SessionInfo{ID: open.id, Name: open.name, SignedIn: open.signedIn, LastUsed: open.lastUsed})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].SignedIn.Before(list[j].SignedIn) })
	return list
}

// end signs out the session with id; "" signs out every session.
func (s *sessions) end(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, open := range s.open {
		if id == "" || open.id == id {
			delete(s.open, token)
		}
	}
}

func (s *sessions) expire(now time.Time) {
	for token, open := range s.open {
		if now.Sub(open.lastUsed) > sessionIdle {
			delete(s.open, token)
		}
	}
}

// signIn checks admin passwords, and slows down guessing: after maxFailures wrong
// ones within failureWindow, it refuses until the window passes.
type signIn struct {
	dataDir string
	verify  func(ctx context.Context, host, password string) error

	mu       sync.Mutex
	failures []time.Time
	// The admin password the page last accepted, for reading the page on the device
	// (WatchDevice). In memory only: on disk there is just its HMAC.
	accepted string
}

// password is the admin password the page last accepted, or empty.
func (v *signIn) password() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.accepted
}

func (v *signIn) accept(password string) {
	v.mu.Lock()
	v.accepted = password
	v.mu.Unlock()
}

const (
	maxFailures   = 5
	failureWindow = 5 * time.Minute
)

func (v *signIn) check(ctx context.Context, host, password string) error {
	if password == "" {
		return status.Error(codes.InvalidArgument, "no password")
	}
	v.mu.Lock()
	now := time.Now()
	kept := v.failures[:0]
	for _, at := range v.failures {
		if now.Sub(at) < failureWindow {
			kept = append(kept, at)
		}
	}
	v.failures = kept
	if len(v.failures) >= maxFailures {
		v.mu.Unlock()
		return status.Error(codes.ResourceExhausted, "too many wrong passwords: wait a few minutes")
	}
	v.mu.Unlock()

	err := v.verify(ctx, host, password)
	switch {
	case err == nil:
		v.remember(password)
		v.accept(password)
		return nil
	case mhs.IsWrongPassword(err):
		v.mu.Lock()
		v.failures = append(v.failures, time.Now())
		v.mu.Unlock()
		return status.Error(codes.Unauthenticated, "wrong password")
	case v.remembered(password):
		// The page could not check (its screen is on), and this is the password it
		// accepted last.
		v.accept(password)
		return nil
	default:
		return status.Errorf(codes.Unavailable, "the SCR01's web page could not check the password: %v", err)
	}
}

func (v *signIn) mac(password string) []byte {
	keyPath := filepath.Join(v.dataDir, macKeyFile)
	key, err := os.ReadFile(keyPath)
	if err != nil || len(key) != 32 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil
		}
		if err := os.MkdirAll(v.dataDir, 0o700); err != nil {
			return nil
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			return nil
		}
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte(password))
	return h.Sum(nil)
}

func (v *signIn) remember(password string) {
	if sum := v.mac(password); sum != nil {
		_ = os.WriteFile(filepath.Join(v.dataDir, macFile), sum, 0o600)
	}
}

func (v *signIn) remembered(password string) bool {
	saved, err := os.ReadFile(filepath.Join(v.dataDir, macFile))
	if err != nil {
		return false
	}
	sum := v.mac(password)
	return sum != nil && hmac.Equal(saved, sum)
}

// pageBases are where the companion, on the SCR01 itself, finds its web page. The
// SCR01's web UI listens on 8443; Samsung's firewall only forwards 192.168.1.1:443 to
// it, for clients on the Wi‑Fi, which the device's own traffic never passes. So
// loopback on 8443 first, then the address a client reached the companion on.
func pageBases(host string) []string {
	return []string{"https://127.0.0.1:8443", "https://" + net.JoinHostPort(host, "8443"), "https://" + host}
}

// unreachable: nothing answered at that address, so the next one may.
func unreachable(err error) bool {
	return err != nil && mhs.AsError(err).Kind == pb.IssueKind_ISSUE_KIND_UNREACHABLE
}

// checkPassword is the default verify: the SCR01's own web page.
func checkPassword(ctx context.Context, host, password string) error {
	var err error
	for _, base := range pageBases(host) {
		if err = mhs.CheckPassword(ctx, base, password); !unreachable(err) {
			return err
		}
	}
	return err
}

// localHost is the companion's address that a call came in on.
func localHost(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok && p.LocalAddr != nil {
		if host, _, err := net.SplitHostPort(p.LocalAddr.String()); err == nil {
			return host
		}
	}
	return "192.168.1.1"
}

// authorize checks the session on every call but SignIn.
type authorize struct{ sessions *sessions }

func (a authorize) check(ctx context.Context) error {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(values) != 1 {
		return status.Error(codes.Unauthenticated, "not signed in")
	}
	got, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || !a.sessions.use(got) {
		return status.Error(codes.Unauthenticated, "not signed in")
	}
	return nil
}

func (a authorize) unary(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if info.FullMethod != pb.CompanionService_SignIn_FullMethodName {
		if err := a.check(ctx); err != nil {
			return nil, err
		}
	}
	return handler(ctx, request)
}

func (a authorize) stream(server any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if err := a.check(stream.Context()); err != nil {
		return err
	}
	return handler(server, stream)
}
