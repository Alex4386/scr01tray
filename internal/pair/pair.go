// Package pair is what the companion and its clients agree on: the certificate
// fingerprint a client pins, and the session it presents after signing in.
package pair

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// Fingerprint is the SHA-256 of a certificate (DER), in hex.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// NewToken makes a session token: 32 random bytes.
func NewToken() string {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

// ErrCertificateChanged is what a client gets when the companion's certificate is
// not the pinned one: reinstalled, or someone else answering at its address.
var ErrCertificateChanged = errors.New("the companion's certificate changed")

// ClientTLS checks the companion's certificate against a pinned fingerprint. With
// none pinned yet, it accepts the first and reports it to seen, for the client to
// pin. The chain and name are not checked: the certificate is the companion's own,
// made on the SCR01.
func ClientTLS(fingerprint string, seen func(string)) *tls.Config {
	want := strings.ToLower(strings.TrimSpace(fingerprint))
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // replaced by the check below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			got := Fingerprint(raw[0])
			if want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				return ErrCertificateChanged
			}
			if seen != nil {
				seen(got)
			}
			return nil
		},
	}
}

// Token is a gRPC per-call credential carrying a session.
type Token string

func (t Token) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(t)}, nil
}

func (Token) RequireTransportSecurity() bool { return true }
