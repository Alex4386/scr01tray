package sip

import (
	"fmt"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const register = "REGISTER sip:192.168.1.1 SIP/2.0\r\n" +
	"Via: SIP/2.0/UDP 192.168.1.20:5062;branch=z9hG4bKabc;rport, SIP/2.0/UDP 10.0.0.1;branch=z9hG4bKdef\r\n" +
	"f: \"Al\" <sip:alice@192.168.1.1>;tag=111\r\n" +
	"t: <sip:alice@192.168.1.1>\r\n" +
	"i: call-1\r\n" +
	"CSeq: 1 REGISTER\r\n" +
	"Contact: <sip:alice@192.168.1.20:5062;transport=udp>;expires=600\r\n" +
	"Subject: a folded\r\n  line\r\n" +
	"l: 0\r\n\r\n"

func TestParse(t *testing.T) {
	m, err := Parse([]byte(register))
	if err != nil {
		t.Fatal(err)
	}
	if m.Method != "REGISTER" || m.CallID() != "call-1" || m.FromTag() != "111" || m.ToTag() != "" {
		t.Fatalf("%+v", m)
	}
	if vias := m.Values("Via"); len(vias) != 2 {
		t.Fatalf("vias %q", vias)
	}
	if m.Get("Subject") != "a folded line" {
		t.Fatalf("subject %q", m.Get("Subject"))
	}
	via, _ := m.TopVia()
	if via.Branch() != "z9hG4bKabc" || via.Port != 5062 || via.Transport != "UDP" {
		t.Fatalf("via %+v", via)
	}
	again, err := Parse(m.Bytes())
	if err != nil || again.Get("From") != m.Get("From") {
		t.Fatal("round trip", err)
	}
}

func TestParseRefuses(t *testing.T) {
	cases := map[string]string{
		"start line":      "REGISTER sip:x\r\n\r\n",
		"no via":          strings.Replace(register, "Via:", "X-Via:", 1),
		"cseq mismatch":   strings.Replace(register, "1 REGISTER", "1 INVITE", 1),
		"bad length":      strings.Replace(register, "l: 0", "l: 99", 1),
		"bad max forward": strings.Replace(register, "l: 0", "Max-Forwards: 300\r\nl: 0", 1),
		"bad header name": strings.Replace(register, "l: 0", "Bad Name: x\r\nl: 0", 1),
		"too many params": strings.Replace(register, "expires=600", manyParams(), 1),
		"status":          "SIP/2.0 99 Nope\r\n\r\n",
	}
	for name, text := range cases {
		m, err := Parse([]byte(text))
		if err == nil && name == "too many params" {
			_, err = ParseAddress(m.Get("Contact"))
		}
		if err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	if _, err := Parse([]byte(strings.Repeat("x", MaxTCPMessage+1))); err != ErrTooLarge {
		t.Fatal(err)
	}
	many := strings.Replace(register, "l: 0", strings.Repeat("X-A: 1\r\n", 100)+"l: 0", 1)
	if _, err := Parse([]byte(many)); err == nil {
		t.Fatal("too many headers parsed")
	}
}

func TestValidateRefusesInjection(t *testing.T) {
	m := &Message{Method: "INVITE", RequestURI: "sip:a@b"}
	m.Add("From", "<sip:x@y>\r\nVia: evil")
	if m.Validate() != ErrUnsafe {
		t.Fatal("CRLF accepted")
	}
	m = &Message{Method: "INVITE", RequestURI: "sip:a@b c"}
	if m.Validate() != ErrUnsafe {
		t.Fatal("space in URI accepted")
	}
}

func TestURIAndAddress(t *testing.T) {
	u, err := ParseURI("sip:010%2D1234@[fe80::1]:5070;transport=tcp?subject=x")
	if err != nil || u.User != "010-1234" || u.Host != "fe80::1" || u.Port != 5070 || u.Params["transport"] != "tcp" {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := ParseURI("sip:user:secret@host"); err == nil {
		t.Fatal("password accepted")
	}
	a, err := ParseAddress(`"Bob" <sip:bob@h>;tag=9`)
	if err != nil || a.Display != "Bob" || a.Params["tag"] != "9" || a.URI.User != "bob" {
		t.Fatalf("%+v", a)
	}
	a, err = ParseAddress(`sip:bob@h;tag=9`)
	if err != nil || a.Params["tag"] != "9" {
		t.Fatalf("%+v", a)
	}
	if got := SplitList(`"a,b" <sip:x>, <sip:y;p=1,2>`); len(got) != 2 {
		t.Fatalf("%q", got)
	}
}

func TestDigestVectors(t *testing.T) {
	// RFC 2617 section 3.5.
	ha1 := hexHash(newHash(MD5), "Mufasa:testrealm@host.com:Circle Of Life")
	if got := DigestResponse(MD5, ha1, "dcd98b7102dd2f0e8b11d0f600bfb0c093", "00000001", "0a4f113b", "auth", "GET", "/dir/index.html"); got != "6629fae49393a05397450978507c4ef1" {
		t.Fatalf("MD5 %s", got)
	}
	// RFC 7616 section 3.9.1.
	nonce, cnonce := "7ypf/xlj9XXwfDPEoM4URrv/xwf94BcCAzFZH4GiTo0v", "f2/wE4q74E6zIJEtWaHKaf5wv/H5QzzpXusqGemxURZJ"
	ha1 = hexHash(newHash(SHA256), "Mufasa:http-auth@example.org:Circle of Life")
	if got := DigestResponse(SHA256, ha1, nonce, "00000001", cnonce, "auth", "GET", "/dir/index.html"); got != "753927fa0e85d155564e2e272a28d1802ca10daf4496794697cf8db5856cb6c1" {
		t.Fatalf("SHA-256 %s", got)
	}
	ha1 = hexHash(newHash(MD5), "Mufasa:http-auth@example.org:Circle of Life")
	if got := DigestResponse(MD5, ha1, nonce, "00000001", cnonce, "auth", "GET", "/dir/index.html"); got != "8ca523f5e9506fed4657c9700eebdbec" {
		t.Fatalf("RFC 7616 MD5 %s", got)
	}
}

func signed(t *testing.T, d *Digest, source, user, password, alg string, nc int) *Message {
	t.Helper()
	m, _ := Parse([]byte(register))
	var challenge string
	for _, c := range d.Challenges(source, false) {
		if strings.Contains(c, "algorithm="+alg) {
			challenge = c
		}
	}
	ch, ok := ParseChallenge(challenge)
	if !ok {
		t.Fatal("challenge")
	}
	m.Add("Authorization", ch.Authorization("REGISTER", "sip:192.168.1.1", user, password, nc))
	return m
}

func TestDigestServer(t *testing.T) {
	d := NewDigest()
	now := time.Unix(1_800_000_000, 0)
	d.SetClock(func() time.Time { return now })
	stored := ComputeHA1("alice", Realm, "correct horse battery")
	lookup := func(u string) (HA1, bool) { return stored, u == "alice" }
	m, _ := Parse([]byte(register))
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != Missing {
		t.Fatal("no credentials", v)
	}
	for i, alg := range []string{MD5, SHA256} {
		if v, user := d.Verify(signed(t, d, "1.2.3.4", "alice", "correct horse battery", alg, i+1), "1.2.3.4", lookup); v != OK || user != "alice" {
			t.Fatal(alg, v)
		}
	}
	if v, _ := d.Verify(signed(t, d, "1.2.3.4", "alice", "wrong", MD5, 3), "1.2.3.4", lookup); v != Failed {
		t.Fatal("wrong password", v)
	}
	if v, _ := d.Verify(signed(t, d, "1.2.3.4", "mallory", "correct horse battery", MD5, 1), "1.2.3.4", lookup); v != Failed {
		t.Fatal("unknown user", v)
	}
	// Another source's nonce is not ours: challenged again, no failure.
	if v, _ := d.Verify(signed(t, d, "1.2.3.4", "alice", "correct horse battery", MD5, 1), "5.6.7.8", lookup); v != Missing {
		t.Fatal("other source", v)
	}
	// Replay of the same nc.
	m = signed(t, d, "1.2.3.4", "alice", "correct horse battery", MD5, 9)
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != OK {
		t.Fatal(v)
	}
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != Stale {
		t.Fatal("replay", v)
	}
	// Old nonce.
	m = signed(t, d, "1.2.3.4", "alice", "correct horse battery", MD5, 20)
	now = now.Add(10 * time.Minute)
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != Stale {
		t.Fatal("stale", v)
	}
	// The digest uri must be the Request-URI: a captured request sent elsewhere fails.
	m = signed(t, d, "1.2.3.4", "alice", "correct horse battery", MD5, 30)
	m.RequestURI = "sip:00112345678@192.168.1.1"
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != Failed {
		t.Fatal("other Request-URI", v)
	}
	m = signed(t, d, "1.2.3.4", "alice", "correct horse battery", MD5, 31)
	m.RequestURI = "SIP:192.168.1.1"
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != OK {
		t.Fatal("same Request-URI written differently", v)
	}
	// Wrong realm counts as no credentials.
	m, _ = Parse([]byte(register))
	m.Add("Authorization", `Digest username="alice", realm="other", nonce="x", uri="sip:x", response="0"`)
	if v, _ := d.Verify(m, "1.2.3.4", lookup); v != Missing {
		t.Fatal("realm", v)
	}
}

func TestRegistrar(t *testing.T) {
	r := NewRegistrar()
	now := time.Unix(1_800_000_000, 0)
	r.SetClock(func() time.Time { return now })
	src := Source{Transport: "UDP", Remote: netip.MustParseAddrPort("192.168.1.20:5062")}
	m, _ := Parse([]byte(register))
	res := r.Register(m, src, false)
	if res.Code != 200 || len(res.Contacts) != 1 || !strings.Contains(res.Contacts[0], "expires=600") {
		t.Fatalf("%+v", res)
	}
	short := strings.Replace(register, "expires=600", "expires=30", 1)
	m, _ = Parse([]byte(short))
	if res := r.Register(m, src, false); res.Code != 423 {
		t.Fatal(res.Code)
	}
	long := strings.Replace(register, "expires=600", "expires=99999", 1)
	m, _ = Parse([]byte(long))
	if res := r.Register(m, src, false); !strings.Contains(res.Contacts[0], "expires=3600") {
		t.Fatal(res.Contacts)
	}
	for i := 0; i < 12; i++ {
		text := strings.Replace(register, "alice@192.168.1.20", fmt.Sprintf("c%d@192.168.1.20", i), 1)
		m, _ = Parse([]byte(text))
		r.Register(m, src, false)
	}
	if n := len(r.Bindings()); n != MaxBindings {
		t.Fatal("cap", n)
	}
	star := strings.Replace(strings.Replace(register, "<sip:alice@192.168.1.20:5062;transport=udp>;expires=600", "*", 1), "l: 0", "Expires: 0\r\nl: 0", 1)
	m, _ = Parse([]byte(star))
	if res := r.Register(m, src, false); res.Code != 200 || len(r.Bindings()) != 0 {
		t.Fatal("star", res.Code, len(r.Bindings()))
	}
	m, _ = Parse([]byte(register))
	r.Register(m, src, false)
	now = now.Add(11 * time.Minute)
	if len(r.Bindings()) != 0 {
		t.Fatal("expired binding kept")
	}
	if got := ShortUserAgent("Linphone 01012345678 desktop/5.2 extra"); strings.Contains(got, "01012345678") || len(got) > 40 {
		t.Fatal(got)
	}
}

const offerAll = "v=0\r\no=- 1 1 IN IP4 192.168.1.20\r\ns=-\r\nc=IN IP4 192.168.1.20\r\nt=0 0\r\n" +
	"m=audio 7078 RTP/AVP 0 8 9 96 97 111 101 100 13\r\n" +
	"a=rtpmap:96 AMR-WB/16000\r\na=fmtp:96 mode-set=0,1,2;crc=1\r\n" +
	"a=rtpmap:97 AMR-WB/16000\r\na=fmtp:97 octet-align=1;mode-set=2,8\r\n" +
	"a=rtpmap:111 opus/48000/2\r\n" +
	"a=rtpmap:101 telephone-event/16000\r\na=rtpmap:100 telephone-event/8000\r\n" +
	"a=sendonly\r\n"

func TestAnswer(t *testing.T) {
	local := Local{Addr: "192.168.1.1", Port: 40000, Opus: true}
	ims := IMSMedia{Codec: CodecAMRWB}
	cases := []struct {
		name    string
		offer   string
		local   Local
		codec   Codec
		pt      int
		event   int
		cn      int
		octet   bool
		modeSet []int
	}{
		{"amr-wb octet, crc skipped", offerAll, local, CodecAMRWB, 97, 101, -1, true, []int{2, 8}},
		{"opus when no amr", strings.NewReplacer(" 96 97", "", "a=rtpmap:96", "a=x:96", "a=rtpmap:97", "a=x:97").Replace(offerAll), local, CodecOpus, 111, -1, -1, false, nil},
		{"g722 without opus codec", strings.NewReplacer(" 96 97", "", "a=rtpmap:96", "a=x:96", "a=rtpmap:97", "a=x:97").Replace(offerAll), Local{Addr: "192.168.1.1", Port: 40000}, CodecG722, 9, 100, 13, false, nil},
		{"order setting", offerAll, Local{Addr: "192.168.1.1", Port: 40000, Order: []Codec{CodecPCMU}}, CodecPCMU, 0, 100, 13, false, nil},
	}
	for _, c := range cases {
		body, ch, err := Answer([]byte(c.offer), c.local, ims)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if ch.Codec != c.codec || ch.PT != c.pt || ch.EventPT != max(c.event, 0) || ch.CNPT != c.cn || ch.OctetAlign != c.octet || !reflect.DeepEqual(ch.ModeSet, c.modeSet) {
			t.Fatalf("%s: %+v", c.name, ch)
		}
		if ch.Direction != "recvonly" || !strings.Contains(string(body), "a=recvonly") {
			t.Fatalf("%s: direction %s", c.name, ch.Direction)
		}
		if ch.RemoteAddr != "192.168.1.20" || ch.RemotePort != 7078 {
			t.Fatalf("%s: remote %+v", c.name, ch)
		}
		if _, err := ParseSDP(body); err != nil {
			t.Fatalf("%s: answer does not parse: %v", c.name, err)
		}
	}
	if _, _, err := Answer([]byte(strings.Replace(offerAll, "RTP/AVP", "RTP/SAVP", 1)), local, ims); err != ErrNoAudio {
		t.Fatal("SAVP", err)
	}
	if _, _, err := Answer([]byte(strings.Replace(offerAll, "0 8 9 96 97 111 101 100 13", "18", 1)), local, ims); err != ErrNoCodec {
		t.Fatal("no codec", err)
	}
	// EVS only with an EVS IMS leg.
	evs := strings.Replace(offerAll, "0 8 9 96 97 111 101 100 13", "98 0", 1) + "a=rtpmap:98 EVS/16000\r\n"
	if _, ch, _ := Answer([]byte(evs), local, ims); ch.Codec != CodecPCMU {
		t.Fatal("EVS taken without IMS EVS", ch.Codec)
	}
	if _, ch, _ := Answer([]byte(evs), local, IMSMedia{Codec: CodecEVS, Known: true}); ch.Codec != CodecEVS {
		t.Fatal("EVS not taken", ch.Codec)
	}
	// Video m= line answered with port 0, in order.
	video := strings.Replace(offerAll, "m=audio", "m=video 9000 RTP/AVP 99\r\nm=audio", 1)
	body, _, err := Answer([]byte(video), local, ims)
	if err != nil || strings.Index(string(body), "m=video 0") > strings.Index(string(body), "m=audio") || !strings.Contains(string(body), "m=video 0") {
		t.Fatalf("video: %v\n%s", err, body)
	}
}

func TestOfferAndReadAnswer(t *testing.T) {
	local := Local{Addr: "192.168.1.1", Port: 40000, SessionID: 5, Version: 1}
	offer := string(Offer(local, IMSMedia{Codec: CodecAMRWB, ModeSet: []int{0, 1, 2}, Known: true}))
	if strings.Contains(offer, "opus") || strings.Contains(offer, "EVS") {
		t.Fatal("opus/EVS offered", offer)
	}
	if !strings.Contains(offer, "m=audio 40000 RTP/AVP 96 97 9 8 0 101 100 13") || !strings.Contains(offer, "mode-set=0,1,2") {
		t.Fatal(offer)
	}
	answer := "v=0\r\nc=IN IP4 192.168.1.20\r\nm=audio 7078 RTP/AVP 9 0 100\r\na=rtpmap:100 telephone-event/8000\r\n"
	ch, err := ReadAnswer([]byte(answer), local, IMSMedia{})
	if err != nil || ch.Codec != CodecG722 || len(ch.Alternates) != 1 || ch.Alternates[0].Codec != CodecPCMU || ch.EventPT != 100 {
		t.Fatalf("%+v %v", ch, err)
	}
	answer = "v=0\r\nc=IN IP4 192.168.1.20\r\nm=audio 7078 RTP/AVP 97\r\na=rtpmap:97 AMR-WB/16000\r\n"
	if ch, _ := ReadAnswer([]byte(answer), local, IMSMedia{}); ch.Codec != CodecAMRWB || !ch.OctetAlign {
		t.Fatalf("%+v", ch)
	}
	if hold, _ := HoldState([]byte(strings.Replace(offerAll, "sendonly", "inactive", 1))); !hold {
		t.Fatal("hold")
	}
}

func TestPolicy(t *testing.T) {
	p := Policy{}
	cases := map[string]int{
		"010-1234-5678": 0, "+821012345678": 0, "0212345678": 0, "15881234": 0,
		"112": 380, "119": 380, "+82112": 380,
		"114": 484, "*23#01012345678": 484, "**21*01012345678#": 484, "#31#010": 484,
		"0601234567": 403, "+14155550100": 403, "00114155550100": 403,
		"70012345": 484, "1234567890": 484, "abc": 484,
	}
	for in, want := range cases {
		if got := p.Check(in); got.Code != want {
			t.Errorf("%s: %d, want %d", in, got.Code, want)
		}
	}
	if got := p.Check("+82 10-1234-5678"); got.Number != "01012345678" {
		t.Fatal(got)
	}
	if got := (Policy{AllowInternational: true}).Check("+14155550100"); got.Code != 0 || got.Number != "+14155550100" {
		t.Fatal(got)
	}
	if user, ok := Target("sip:010-1234-5678;phone-context=x@192.168.1.1"); !ok || user != "010-1234-5678" {
		t.Fatal(user)
	}
	if user, _ := Target("tel:+821012345678"); user != "+821012345678" {
		t.Fatal(user)
	}
	w := NewWindow()
	now := time.Unix(0, 0)
	w.SetClock(func() time.Time { return now })
	for i := 0; i < 3; i++ {
		if !w.Take(3) {
			t.Fatal("take")
		}
	}
	if w.Take(3) {
		t.Fatal("over limit")
	}
	now = now.Add(time.Hour)
	if !w.Take(3) {
		t.Fatal("window did not move")
	}
}

func TestCauses(t *testing.T) {
	for _, c := range []struct{ precise, cause, want int }{
		{17, -1, 486}, {21, 0, 603}, {-1, 4, 486}, {-1, 16, 603}, {-1, 7, 404}, {28, 0, 484}, {-1, -1, 480}, {34, 0, 503},
	} {
		if got := StatusForCause(c.precise, c.cause); got != c.want {
			t.Errorf("%d/%d: %d", c.precise, c.cause, got)
		}
	}
}

func TestIMSMedia(t *testing.T) {
	output := "SIP/2.0 183\nm=audio 1234 RTP/AVP 104 110\na=rtpmap:104 AMR-WB/16000\na=fmtp:104 mode-set=0,1,2;octet-align=0\n" +
		"m=audio 1236 RTP/AVP 105 116\na=rtpmap:105 AMR-WB/16000\na=fmtp:105 octet-align=1;mode-set=2\na=rtpmap:116 telephone-event/16000\nSIP/2.0 200\n"
	ims := ParseIMSMedia(output)
	if !ims.Known || ims.Codec != CodecAMRWB || !ims.OctetAlign || !reflect.DeepEqual(ims.ModeSet, []int{2}) || ims.TelephoneEventPT != 116 || ims.TelephoneEventClock != 16000 {
		t.Fatalf("%+v", ims)
	}
	if ims := ParseIMSMedia(""); ims.Known || ims.Codec != CodecAMRWB {
		t.Fatalf("%+v", ims)
	}
	if strings.Contains(IMSMediaCommand, "c=") || strings.Contains(IMSMediaCommand, "o=") {
		t.Fatal("command reads c= or o= lines")
	}
}

func TestCallMachine(t *testing.T) {
	type step struct {
		ev   Event
		want []Action
		st   State
	}
	run := func(name string, c *Call, steps []step) {
		for i, s := range steps {
			got := c.Next(s.ev)
			if !reflect.DeepEqual(got, s.want) || c.State != s.st {
				t.Fatalf("%s step %d: %v %s, want %v %s", name, i, got, c.State, s.want, s.st)
			}
		}
	}
	run("outgoing", NewOutgoing(), []step{
		{EvAndroidActive, []Action{ActStartPoller, ActJoinMedia}, OutDialing},
		{EvMediaStarted, []Action{ActProgress}, OutDialing},
		{EvPreciseAlerting, nil, OutAlerting},
		{EvPreciseActive, []Action{ActStopPoller, ActOK}, OutConnected},
		{EvAck, []Action{ActStartUplink}, Connected},
		{EvBye, []Action{ActStopMedia, ActEndCall}, Idle},
	})
	run("ringing first", NewOutgoing(), []step{
		{EvAndroidActive, []Action{ActStartPoller, ActJoinMedia}, OutDialing},
		{EvPreciseAlerting, []Action{ActRinging}, OutAlerting},
		{EvMediaStarted, []Action{ActProgress}, OutAlerting},
		{EvAndroidIdle, []Action{ActStopPoller, ActStopMedia, ActFinal}, Idle},
	})
	run("fallback", NewOutgoing(), []step{
		{EvAndroidActive, []Action{ActStartPoller, ActJoinMedia}, OutDialing},
		{EvNoPrecise, nil, OutDialing},
		{EvMediaStarted, []Action{ActProgress, ActStopPoller, ActOK}, OutConnected},
		{EvAckTimeout, []Action{ActBye, ActStopMedia, ActEndCall}, Idle},
	})
	run("cancel", NewOutgoing(), []step{
		{EvAndroidActive, []Action{ActStartPoller, ActJoinMedia}, OutDialing},
		{EvCancel, []Action{ActStopPoller, ActTerminated, ActStopMedia, ActEndCall}, Idle},
	})
	run("bye after 180", NewOutgoing(), []step{
		{EvAndroidActive, []Action{ActStartPoller, ActJoinMedia}, OutDialing},
		{EvPreciseAlerting, []Action{ActRinging}, OutAlerting},
		{EvBye, []Action{ActStopPoller, ActTerminated, ActStopMedia, ActEndCall}, Idle},
	})
	run("cancel preparing", NewOutgoing(), []step{{EvCancel, []Action{ActTerminated, ActEndCall}, Idle}})
	run("place failed", NewOutgoing(), []step{{EvPlaceFailed, []Action{ActFinal}, Idle}})
	run("incoming", NewIncoming(), []step{
		{EvBranchAnswered, []Action{ActAckBranch, ActCancelBranches, ActAnswer}, InAnswering},
		{EvAndroidActive, []Action{ActJoinMedia}, InAnswering},
		{EvMediaStarted, []Action{ActStartUplink}, Connected},
		{EvMediaTimeout, []Action{ActBye, ActStopMedia, ActEndCall}, Idle},
	})
	run("answered elsewhere", NewIncoming(), []step{{EvAndroidActive, []Action{ActCancelBranches}, Idle}})
	run("all declined", NewIncoming(), []step{{EvBranchesFailed, nil, Idle}})
	run("no media", NewIncoming(), []step{
		{EvBranchAnswered, []Action{ActAckBranch, ActCancelBranches, ActAnswer}, InAnswering},
		{EvNoMediaTimeout, []Action{ActBye, ActStopMedia, ActEndCall}, Idle},
	})
	run("stop connected", &Call{State: Connected}, []step{{EvStop, []Action{ActStopPoller, ActBye, ActStopMedia, ActEndCall}, Idle}})
}

func TestGuard(t *testing.T) {
	g := NewGuard()
	now := time.Unix(1_800_000_000, 0)
	g.SetClock(func() time.Time { return now })
	for i := 0; i < GuardFreeTries; i++ {
		if !g.Admit("a") {
			t.Fatal("held early", i)
		}
		g.Fail("a")
	}
	if g.Admit("a") {
		t.Fatal("not held")
	}
	if !g.Admit("b") {
		t.Fatal("other source held")
	}
	now = now.Add(2 * time.Minute)
	if !g.Admit("a") {
		t.Fatal("held too long")
	}
	if g.FailuresLastHour() != GuardFreeTries {
		t.Fatal(g.FailuresLastHour())
	}
	for i := 0; i < GuardRate; i++ {
		g.Admit("c")
	}
	if g.Admit("c") {
		t.Fatal("rate")
	}
}

func manyParams() string {
	var parts []string
	for i := 0; i < 40; i++ {
		parts = append(parts, fmt.Sprintf("p%d=1", i))
	}
	return strings.Join(parts, ";")
}

func TestGuardSourceCap(t *testing.T) {
	g := NewGuard()
	now := time.Unix(1_800_000_000, 0)
	g.SetClock(func() time.Time { return now })
	for i := 0; i < GuardFreeTries; i++ {
		g.Fail("held")
	}
	for i := 0; i < 3*guardMaxSources; i++ {
		g.Admit("src-" + strconv.Itoa(i))
	}
	if len(g.sources) > guardMaxSources || g.order.Len() != len(g.sources) {
		t.Fatalf("%d sources, %d in order", len(g.sources), g.order.Len())
	}
	if g.Admit("held") {
		t.Error("a held source was forgotten")
	}
}
