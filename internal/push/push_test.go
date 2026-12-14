package push

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSealOpens(t *testing.T) {
	key, _ := NewKey()
	sealed, err := Seal(key, []byte("ring"))
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := Open(key, sealed); err != nil || string(plain) != "ring" {
		t.Fatalf("%q %v", plain, err)
	}
	other, _ := NewKey()
	flipped := append([]byte(nil), sealed...)
	flipped[len(flipped)-1] ^= 1
	v2 := append([]byte(nil), sealed...)
	v2[0] = 2
	for name, test := range map[string]struct{ key, sealed []byte }{
		"flipped": {key, flipped}, "wrong key": {other, sealed}, "version 2": {key, v2}, "short": {key, sealed[:10]},
	} {
		if _, err := Open(test.key, test.sealed); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := Seal(key[:16], []byte("x")); err != ErrKey {
		t.Errorf("short key: %v", err)
	}
}

// signed is inaba's internal/pushrelay/relay.go signed(), copied: what the relay
// checks.
func signed(key ed25519.PublicKey, header string, body []byte, now time.Time) bool {
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		if v, ok := strings.CutPrefix(part, "t="); ok {
			ts = v
		} else if v, ok := strings.CutPrefix(part, "s="); ok {
			sig = v
		}
	}
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.Unix(t, 0)).Abs() > 5*time.Minute {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	return err == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, append([]byte(ts+"."), body...), raw)
}

func TestSignVerifiesAsTheRelayChecks(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	body := []byte(`{"handle":"h"}`)
	now := time.Unix(1_800_000_000, 0)
	header := Sign(private, now, body)
	if !signed(public, header, body, now) || signed(public, header, []byte("x"), now) || signed(public, header, body, now.Add(6*time.Minute)) {
		t.Fatal(header)
	}
}

func TestSend(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	var got []byte
	var header string
	statusCode := http.StatusOK
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/send" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		got, _ = io.ReadAll(r.Body)
		header = r.Header.Get(SignatureHeader)
		w.WriteHeader(statusCode)
	}))
	defer server.Close()
	client := server.Client()
	in := RelayRequest{Handle: "h", Sealed: "s", High: true, Once: true}
	if err := Send(t.Context(), client, server.URL+"/", private, in); err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"handle":"h","sealed":"s","high":true,"once":true}` {
		t.Errorf("body %s", got)
	}
	if !signed(public, header, got, time.Now()) {
		t.Errorf("signature %s", header)
	}
	for code, want := range map[int]error{
		http.StatusGone: ErrGone, http.StatusTooManyRequests: ErrRateLimited, http.StatusUnauthorized: ErrUnauthorized,
		http.StatusBadRequest: ErrRejected, http.StatusNotFound: ErrRejected, http.StatusMethodNotAllowed: ErrRejected,
	} {
		statusCode = code
		if err := Send(t.Context(), client, server.URL, private, in); err != want {
			t.Errorf("%d: %v", code, err)
		}
	}
	statusCode = http.StatusBadGateway
	err := Send(t.Context(), client, server.URL, private, in)
	if !Temporary(err) {
		t.Errorf("502: %v", err)
	}
	server.Close()
	if err := Send(t.Context(), client, server.URL, private, in); !Temporary(err) {
		t.Errorf("closed: %v", err)
	}
	if err := Send(t.Context(), client, "http://relay.example", private, in); Temporary(err) || err == nil {
		t.Errorf("http relay: %v", err)
	}
}

func TestRegister(t *testing.T) {
	var got RegisterRequest
	refuse := ""
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/register" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if refuse != "" {
			http.Error(w, refuse, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"handle": "H", "expires": 1900000000})
	}))
	defer server.Close()
	in := RegisterRequest{Platform: "apns", Token: "ab", Sandbox: true, ServerKey: "k", App: VoIPApp("me.example.app")}
	out, err := Register(t.Context(), server.Client(), server.URL, in)
	if err != nil || out.Handle != "H" || out.Expires != 1900000000 || got != in || got.App != "voip:me.example.app" {
		t.Fatalf("%+v %v %+v", out, err, got)
	}
	refuse = "app is the phone's (none)"
	if _, err := Register(t.Context(), server.Client(), server.URL, in); err == nil || !strings.Contains(err.Error(), refuse) {
		t.Errorf("refusal: %v", err)
	}
}

func TestCheckRelay(t *testing.T) {
	for relay, ok := range map[string]bool{
		DefaultRelay: true, "https://relay.example/base": true, "http://relay.example": false,
		"https://user@relay.example": false, "https://relay.example/?a=1": false, "https://": false,
		"relay.example": false, "https://relay.example/#x": false, "https://" + strings.Repeat("a", 200) + ".example": false,
	} {
		if err := CheckRelay(relay); (err == nil) != ok {
			t.Errorf("%s: %v", relay, err)
		}
	}
}
