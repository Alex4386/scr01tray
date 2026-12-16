// Package companionclient connects to the companion on the SCR01, signing in with
// the SCR01's admin password.
package companionclient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
)

// Port is the companion's TCP port (internal/companion.Port).
const Port = model.CompanionPort

// Login is what a client keeps: no pairing, only the SCR01's address and admin
// password, and the certificate fingerprint once seen.
type Login struct {
	// host, or host:port.
	Address string
	// Empty until the first connection; then pinned.
	Fingerprint string
	Password    string
	// Shown in the companion app's list of signed-in devices.
	ClientName string
	// Never sign in without a pinned Fingerprint (a companion reached over the
	// internet): Dial refuses with ErrNotTrusted before any network.
	RequirePin bool
}

// ErrNoPassword is returned without trying when the client has no admin password.
var ErrNoPassword = errors.New("no admin password: set it in Settings")

// ErrNotTrusted is returned without trying when the login needs a pin and has none.
var ErrNotTrusted = errors.New("the companion's certificate is not trusted yet: compare it in Settings")

// Conn is a connection that signs in by itself: before the first call, and again
// when the companion forgot the session (it restarted).
type Conn struct {
	Client pb.CompanionServiceClient

	conn     *grpc.ClientConn
	password string
	name     string

	mu          sync.Mutex
	session     string
	fingerprint string
	// The sign-in in flight, nil when none: one at a time, so concurrent first calls
	// send one SignIn (the companion's limiter refuses a second from the same address
	// while it checks the first).
	signing *signInFlight
}

// signInFlight is one SignIn in progress; done closes when it ends.
type signInFlight struct {
	done chan struct{}
	err  error
	// The leader's own context ended: its error is not the waiters' answer.
	leaderGone bool
	// waiters counts the calls that joined it, under Conn.mu. Tests wait on it.
	waiters int
}

// Dial connects lazily: the first call opens the connection.
func Dial(login Login) (*Conn, error) {
	if login.RequirePin && strings.TrimSpace(login.Fingerprint) == "" {
		return nil, ErrNotTrusted
	}
	if login.Password == "" {
		return nil, ErrNoPassword
	}
	address := withPort(login.Address)
	c := &Conn{password: login.Password, name: login.ClientName, fingerprint: login.Fingerprint}
	conn, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(credentials.NewTLS(pair.ClientTLS(login.Fingerprint, c.saw))),
		grpc.WithPerRPCCredentials(sessionCredentials{c}),
		grpc.WithUnaryInterceptor(c.unary),
		grpc.WithStreamInterceptor(c.stream),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: time.Minute, Timeout: 20 * time.Second}),
		// On the same Wi‑Fi a companion answers at once. The SCR01 drops packets to a
		// port it does not serve, so a wrong address would otherwise hang for the
		// system's TCP timeout (over a minute) before the client tries the next one.
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, "tcp", address)
		}),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.DefaultConfig, MinConnectTimeout: 5 * time.Second}),
	)
	if err != nil {
		return nil, err
	}
	c.conn = conn
	c.Client = pb.NewCompanionServiceClient(conn)
	return c, nil
}

func (c *Conn) Close() { _ = c.conn.Close() }

func withPort(address string) string {
	if _, _, err := net.SplitHostPort(address); err != nil {
		return net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(Port))
	}
	return address
}

// Certificate makes a TLS handshake with the companion at address and returns its
// certificate's fingerprint. Nothing is sent: no password, no call.
func Certificate(ctx context.Context, address string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var seen string
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    pair.ClientTLS("", func(fingerprint string) { seen = fingerprint }),
	}
	conn, err := dialer.DialContext(ctx, "tcp", withPort(address))
	if err != nil {
		return "", err
	}
	_ = conn.Close()
	if seen == "" {
		return "", errors.New("the companion sent no certificate")
	}
	return seen, nil
}

// Fingerprint is the companion's certificate fingerprint: pinned, or seen on the
// first connection. Empty before any connection.
func (c *Conn) Fingerprint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fingerprint
}

func (c *Conn) saw(fingerprint string) {
	c.mu.Lock()
	c.fingerprint = fingerprint
	c.mu.Unlock()
}

func (c *Conn) currentSession() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// signIn gets a session when there is none. One sign-in at a time: calls that come
// while one is in flight wait for it and share its answer, unless the leader's own
// context ended (cancelled, timed out), when one of them tries again.
func (c *Conn) signIn(ctx context.Context) error {
	for {
		c.mu.Lock()
		if c.session != "" {
			c.mu.Unlock()
			return nil
		}
		if flight := c.signing; flight != nil {
			flight.waiters++
			c.mu.Unlock()
			select {
			case <-flight.done:
			case <-ctx.Done():
				return ctx.Err()
			}
			if flight.err == nil || flight.leaderGone {
				continue
			}
			return flight.err
		}
		flight := &signInFlight{done: make(chan struct{})}
		c.signing = flight
		c.mu.Unlock()

		response, err := c.Client.SignIn(ctx, &pb.SignInRequest{Password: c.password, ClientName: c.name})

		c.mu.Lock()
		if err == nil {
			c.session = response.GetSession()
		}
		flight.err = err
		flight.leaderGone = err != nil && ctx.Err() != nil
		c.signing = nil
		c.mu.Unlock()
		close(flight.done)
		return err
	}
}

// forgetSession drops the session the companion refused, unless another call has
// already replaced it with a fresh one.
func (c *Conn) forgetSession(old string) {
	c.mu.Lock()
	if c.session == old {
		c.session = ""
	}
	c.mu.Unlock()
}

// sentSessionKey carries the session a call sends, so that a call the companion
// refuses forgets that session and not a newer one.
type sentSessionKey struct{}

func withSession(ctx context.Context, session string) context.Context {
	return context.WithValue(ctx, sentSessionKey{}, session)
}

func (c *Conn) unary(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if method == pb.CompanionService_SignIn_FullMethodName {
		return invoker(ctx, method, req, reply, cc, opts...)
	}
	if err := c.signIn(ctx); err != nil {
		return err
	}
	sent := c.currentSession()
	err := invoker(withSession(ctx, sent), method, req, reply, cc, opts...)
	if status.Code(err) != codes.Unauthenticated {
		return err
	}
	// The companion restarted and forgot the session: once more.
	c.forgetSession(sent)
	if err := c.signIn(ctx); err != nil {
		return err
	}
	sent = c.currentSession()
	return invoker(withSession(ctx, sent), method, req, reply, cc, opts...)
}

func (c *Conn) stream(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	if err := c.signIn(ctx); err != nil {
		return nil, err
	}
	return streamer(withSession(ctx, c.currentSession()), desc, cc, method, opts...)
}

// sessionCredentials sends the session on every call but SignIn.
type sessionCredentials struct{ c *Conn }

func (s sessionCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	if info, ok := credentials.RequestInfoFromContext(ctx); ok && info.Method == pb.CompanionService_SignIn_FullMethodName {
		return nil, nil
	}
	session, ok := ctx.Value(sentSessionKey{}).(string)
	if !ok {
		session = s.c.currentSession()
	}
	if session != "" {
		return map[string]string{"authorization": "Bearer " + session}, nil
	}
	return nil, nil
}

func (sessionCredentials) RequireTransportSecurity() bool { return true }

// Capabilities asks once, with a short timeout: whether the companion answers.
func Capabilities(ctx context.Context, c *Conn) (*pb.Capabilities, error) {
	return capabilities(ctx, c, false)
}

// ReprobeRoot has the companion ask su again now, and answers its capabilities.
func ReprobeRoot(ctx context.Context, c *Conn) (*pb.Capabilities, error) {
	return capabilities(ctx, c, true)
}

func capabilities(ctx context.Context, c *Conn, recheckRoot bool) (*pb.Capabilities, error) {
	// su is tried at several paths, up to 5 seconds each: give a reprobe the time.
	timeout := 8 * time.Second
	if recheckRoot {
		timeout = 40 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, err := c.Client.GetCapabilities(ctx, &pb.GetCapabilitiesRequest{RecheckRoot: recheckRoot})
	if err != nil {
		return nil, err
	}
	return response.Capabilities, nil
}

// InstallUpdate sends the APK at path to the companion, in parts.
func InstallUpdate(ctx context.Context, c *Conn, path, version string) (*pb.InstallUpdateResponse, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	upload, err := c.Client.InstallUpdate(ctx)
	if err != nil {
		return nil, err
	}
	if err := upload.Send(&pb.InstallUpdateRequest{Part: &pb.InstallUpdateRequest_Info{Info: &pb.UpdateInfo{
		Version: version, Size: int64(len(data)), Sha256: hex.EncodeToString(sum[:]),
	}}}); err != nil {
		return nil, err
	}
	const chunk = 256 << 10
	for start := 0; start < len(data); start += chunk {
		end := min(start+chunk, len(data))
		if err := upload.Send(&pb.InstallUpdateRequest{Part: &pb.InstallUpdateRequest_Chunk{Chunk: data[start:end]}}); err != nil {
			break // CloseAndRecv says why
		}
	}
	return upload.CloseAndRecv()
}
