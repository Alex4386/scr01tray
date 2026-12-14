package push

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultRelay is the inaba push relay SCR01 Tray registers with.
const DefaultRelay = "https://inaba-relay.alex4386.me"

// SignatureHeader carries the companion's signature of what it asks the relay to
// send: "t=<unix seconds>,s=<base64url Ed25519 signature of "<t>.<body>">".
const SignatureHeader = "Inaba-Signature"

// Sign is the SignatureHeader value for body at t, byte for byte inaba's push.Sign.
func Sign(key ed25519.PrivateKey, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",s=" + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, append([]byte(ts+"."), body...)))
}

// RelayRequest is what /v1/send takes (inaba's push.RelayRequest, the fields used).
type RelayRequest struct {
	Handle   string `json:"handle"`
	Sealed   string `json:"sealed"`
	High     bool   `json:"high,omitempty"`
	Collapse string `json:"collapse,omitempty"`
	// Once: delivered now or not at all.
	Once bool `json:"once,omitempty"`
}

// RegisterRequest is what /v1/register takes (inaba's pushrelay.RegisterRequest).
type RegisterRequest struct {
	Platform  string `json:"platform"`
	Token     string `json:"token"`
	Sandbox   bool   `json:"sandbox,omitempty"`
	ServerKey string `json:"server_key"`
	App       string `json:"app,omitempty"`
}

// RegisterResponse is the relay's handle for a push token, and when it stops
// working (Unix seconds).
type RegisterResponse struct {
	Handle  string `json:"handle"`
	Expires int64  `json:"expires"`
}

// VoIPApp is the register request's app for an app rung for calls.
func VoIPApp(bundleID string) string { return "voip:" + bundleID }

// CheckRelay accepts a relay URL: https, a host, no user info, query or fragment, at
// most 200 characters.
func CheckRelay(relay string) error {
	if len(relay) > 200 {
		return errors.New("the relay URL is too long")
	}
	u, err := url.Parse(relay)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" {
		return errors.New("the relay is not an https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return errors.New("the relay URL has more than a host and a path")
	}
	return nil
}

// Errors of Send. None carries the handle, the body or the sealed text.
var (
	// ErrGone: the handle no longer works (410): forget the target.
	ErrGone = errors.New("push relay: the handle is gone")
	// ErrRateLimited: too many pushes to the device this minute (429).
	ErrRateLimited = errors.New("push relay: rate limited")
	// ErrUnauthorized: the signature was refused (401): a clock more than 5 min off,
	// or a handle registered with another key.
	ErrUnauthorized = errors.New("push relay: signature refused")
	// ErrRejected: the relay refused the request (400), or has no such path (an old
	// relay: 404, 405).
	ErrRejected = errors.New("push relay: request refused")
)

// TemporaryError is a transport error or a status worth one more try.
type TemporaryError struct{ Status int }

func (e *TemporaryError) Error() string {
	if e.Status == 0 {
		return "push relay: unreachable"
	}
	return fmt.Sprintf("push relay: status %d", e.Status)
}

// Temporary says whether err is worth trying again.
func Temporary(err error) bool {
	var temporary *TemporaryError
	return errors.As(err, &temporary)
}

func endpoint(relay, path string) string { return strings.TrimSuffix(relay, "/") + path }

// Send signs the request with key and posts it to the relay's /v1/send.
func Send(ctx context.Context, client *http.Client, relay string, key ed25519.PrivateKey, in RelayRequest) error {
	if err := CheckRelay(relay); err != nil {
		return err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(relay, "/v1/send"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SignatureHeader, Sign(key, time.Now(), body))
	res, err := client.Do(req)
	if err != nil {
		return &TemporaryError{}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	res.Body.Close()
	switch code := res.StatusCode; {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusGone:
		return ErrGone
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code == http.StatusUnauthorized:
		return ErrUnauthorized
	case code == http.StatusBadRequest, code == http.StatusNotFound, code == http.StatusMethodNotAllowed:
		return ErrRejected
	default:
		return &TemporaryError{Status: code}
	}
}

// Register asks the relay for a handle. A refusal's error is the relay's own text,
// which says what is wrong.
func Register(ctx context.Context, client *http.Client, relay string, in RegisterRequest) (RegisterResponse, error) {
	if err := CheckRelay(relay); err != nil {
		return RegisterResponse{}, err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return RegisterResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(relay, "/v1/register"), bytes.NewReader(body))
	if err != nil {
		return RegisterResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return RegisterResponse{}, fmt.Errorf("push relay: unreachable: %w", err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
	if res.StatusCode != http.StatusOK {
		text := strings.TrimSpace(string(data))
		if len(text) > 200 {
			text = text[:200]
		}
		if text == "" {
			text = res.Status
		}
		return RegisterResponse{}, fmt.Errorf("push relay: %s", text)
	}
	var out RegisterResponse
	if err := json.Unmarshal(data, &out); err != nil || out.Handle == "" {
		return RegisterResponse{}, errors.New("push relay: an answer without a handle")
	}
	return out, nil
}
