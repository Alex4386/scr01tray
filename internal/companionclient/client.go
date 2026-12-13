// Package companionclient connects to the companion on the SCR01, signing in with
// the SCR01's admin password.
package companionclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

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
const Port = 50551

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
}

// ErrNoPassword is returned without trying when the client has no admin password.
var ErrNoPassword = errors.New("no admin password: set it in Settings")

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
}

// Dial connects lazily: the first call opens the connection.
func Dial(login Login) (*Conn, error) {
	if login.Password == "" {
		return nil, ErrNoPassword
	}
	address := login.Address
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, strconv.Itoa(Port))
	}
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

// signIn gets a session when there is none.
func (c *Conn) signIn(ctx context.Context) error {
	if c.currentSession() != "" {
		return nil
	}
	response, err := c.Client.SignIn(ctx, &pb.SignInRequest{Password: c.password, ClientName: c.name})
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.session = response.GetSession()
	c.mu.Unlock()
	return nil
}

func (c *Conn) forgetSession() {
	c.mu.Lock()
	c.session = ""
	c.mu.Unlock()
}

func (c *Conn) unary(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if method == pb.CompanionService_SignIn_FullMethodName {
		return invoker(ctx, method, req, reply, cc, opts...)
	}
	if err := c.signIn(ctx); err != nil {
		return err
	}
	err := invoker(ctx, method, req, reply, cc, opts...)
	if status.Code(err) != codes.Unauthenticated {
		return err
	}
	// The companion restarted and forgot the session: once more.
	c.forgetSession()
	if err := c.signIn(ctx); err != nil {
		return err
	}
	return invoker(ctx, method, req, reply, cc, opts...)
}

func (c *Conn) stream(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	if err := c.signIn(ctx); err != nil {
		return nil, err
	}
	return streamer(ctx, desc, cc, method, opts...)
}

// sessionCredentials sends the session on every call but SignIn.
type sessionCredentials struct{ c *Conn }

func (s sessionCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	if info, ok := credentials.RequestInfoFromContext(ctx); ok && info.Method == pb.CompanionService_SignIn_FullMethodName {
		return nil, nil
	}
	if session := s.c.currentSession(); session != "" {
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
