package mms

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"golang.org/x/text/encoding/korean"
)

func TestWriterReaderRoundTrip(t *testing.T) {
	for _, n := range []uint64{0, 1, 127, 128, 300, 16383, 16384, 1 << 20, 1<<32 - 1} {
		w := &writer{}
		w.uintvar(n)
		r := &reader{data: w.buf}
		if got, err := r.uintvar(); err != nil || got != n {
			t.Errorf("uintvar %d: got %d, %v", n, got, err)
		}
		w = &writer{}
		w.longInteger(n)
		r = &reader{data: w.buf}
		if got, err := r.longInteger(); err != nil || got != n {
			t.Errorf("longInteger %d: got %d, %v", n, got, err)
		}
	}
	for _, n := range []int{0, 30, 31, 200, 70000} {
		w := &writer{}
		w.valueLength(n)
		w.bytes(make([]byte, n))
		r := &reader{data: w.buf}
		if got, err := r.valueLength(); err != nil || got != n {
			t.Errorf("valueLength %d: got %d, %v", n, got, err)
		}
	}
	w := &writer{}
	w.encodedString("안녕 hello", charsetUTF8)
	if got, err := (&reader{data: w.buf}).encodedString(); err != nil || got != "안녕 hello" {
		t.Errorf("encodedString: %q %v", got, err)
	}
}

func TestReaderRejectsBadLengths(t *testing.T) {
	for _, data := range [][]byte{
		{31, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F}, // value length far past the end
		{20, 1, 2},                         // short length past the end
		{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
	} {
		r := &reader{data: data}
		if _, err := r.valueLength(); err == nil {
			if _, err := r.uintvar(); err == nil {
				t.Errorf("%x: no error", data)
			}
		}
	}
}

func sendReq() *SendReq {
	return &SendReq{
		TransactionID: "T1", Date: time.Unix(1_800_000_000, 0), To: []string{"+821012345678", "01098765432", "010-1111-2222"},
		Subject: "제목", Text: "안녕하세요 hello",
		Attachments: []Attachment{{ContentType: "image/jpeg", Name: "photo.JPG", Data: []byte{0xFF, 0xD8, 0xFF, 0xD9}}},
	}
}

func TestComposeSendReqHeaders(t *testing.T) {
	pdu, err := ComposeSendReq(&SendReq{TransactionID: "T1", To: []string{"01012345678"}, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	want := "8c80" + "98" + hex.EncodeToString([]byte("T1\x00")) + "8d92" + "89" + "0181" +
		"97" + "17" + "ea" + hex.EncodeToString([]byte("01012345678/TYPE=PLMN\x00")) +
		"8a80" + "88" + "05" + "81" + "03" + "093a80" + "8f81" + "8681" + "9081" + "84"
	if got := hex.EncodeToString(pdu); !strings.HasPrefix(got, want) {
		t.Fatalf("headers:\n got %s\nwant %s...", got, want)
	}
	// Content-Type: value length, related (0x33), start <smil>, type application/smil.
	rest := pdu[len(want)/2:]
	ct := append([]byte{0xB3, paramStartDep}, []byte("<smil>\x00")...)
	ct = append(ct, paramTypeMR)
	ct = append(ct, []byte("application/smil\x00")...)
	if rest[0] != byte(len(ct)) || !bytes.Equal(rest[1:1+len(ct)], ct) {
		t.Fatalf("content type: %x", rest[:1+len(ct)])
	}
	if rest[1+len(ct)] != 2 {
		t.Fatalf("parts: %d", rest[1+len(ct)])
	}
	if _, err := ComposeSendReq(&SendReq{Text: "x"}); err != ErrNoRecipients {
		t.Errorf("no recipients: %v", err)
	}
	if _, err := ComposeSendReq(&SendReq{To: []string{"1"}}); err != ErrEmpty {
		t.Errorf("empty: %v", err)
	}
}

// asRetrieveConf turns our m-send-req into an m-retrieve-conf with the same body.
func asRetrieveConf(pdu []byte) []byte {
	out := append([]byte(nil), pdu...)
	out[1] = TypeRetrieveConf
	return out
}

func TestSendReqRoundTrip(t *testing.T) {
	req := sendReq()
	pdu, err := ComposeSendReq(req)
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeRetrieveConf(asRetrieveConf(pdu))
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "제목" || m.TransactionID != "T1" || m.Date != 1_800_000_000 || m.From != "" {
		t.Errorf("headers: %+v", m)
	}
	if strings.Join(m.To, " ") != "+821012345678 01098765432 01011112222" {
		t.Errorf("to: %v", m.To)
	}
	if m.ContentType.Media != MediaRelated || m.ContentType.Start != "<smil>" || m.ContentType.Type != MediaSMIL {
		t.Errorf("content type: %+v", m.ContentType)
	}
	if len(m.Parts) != 3 {
		t.Fatalf("parts: %d", len(m.Parts))
	}
	if !m.Parts[0].IsSMIL() || !strings.Contains(string(m.Parts[0].Data), `<img src="photo.jpg"`) ||
		!strings.Contains(string(m.Parts[0].Data), `<text src="text_0.txt"`) {
		t.Errorf("smil: %s", m.Parts[0].Data)
	}
	if m.Parts[1].Text() != "안녕하세요 hello" || m.Parts[1].Charset != charsetUTF8 || m.Parts[1].ContentID != "<text_0>" {
		t.Errorf("text: %+v", m.Parts[1])
	}
	img := m.Parts[2]
	if img.ContentType != MediaJPEG || img.DisplayName() != "photo.jpg" || img.ContentID != "<photo>" ||
		img.ContentLocation != "photo.jpg" || !bytes.Equal(img.Data, []byte{0xFF, 0xD8, 0xFF, 0xD9}) {
		t.Errorf("image: %+v", img)
	}
}

func TestSendNames(t *testing.T) {
	req := &SendReq{To: []string{"1"}, Attachments: []Attachment{
		{ContentType: "image/png", Name: "../../etc/x.png"},
		{ContentType: "image/png", Name: "x.png"},
		{ContentType: "image/jpeg", Name: "사진.jpg"},
		{ContentType: "text/x-vcard", Name: "card"},
		{ContentType: "image/jpeg", Name: "a.jpeg"},
	}}
	var names []string
	for _, p := range req.Parts()[1:] {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, " "); got != "x.png image2.png image3.jpg card.vcf a.jpeg" {
		t.Errorf("names: %s", got)
	}
}

func mixedPDU(t *testing.T) []byte {
	t.Helper()
	euckr, _ := korean.EUCKR.NewEncoder().String("한글 문자")
	w := &writer{}
	w.octet(fieldMessageType)
	w.octet(TypeRetrieveConf)
	w.octet(fieldMessageID)
	w.text("MID1")
	w.octet(fieldMMSVersion)
	w.octet(version12)
	w.octet(fieldFrom)
	w.withLength(func(v *writer) { v.octet(tokenAddressPresent); v.text("+821055556666/TYPE=PLMN") })
	w.octet(fieldTo)
	w.text("01012345678/TYPE=PLMN")
	w.octet(fieldCc)
	w.text("01077778888/TYPE=PLMN")
	w.octet(fieldSubject)
	w.encodedString(euckr, charsetEUCKR)
	w.octet(0x77) // application header "x-y: z"
	w.bytes([]byte("-y\x00z\x00"))
	w.octet(fieldRetrieveStatus)
	w.octet(ResponseOK)
	w.octet(fieldContentType)
	w.shortInteger(mediaCode(MediaMixed))
	w.uintvar(3)
	// Text without a charset, in EUC-KR.
	h := &writer{}
	h.shortInteger(mediaCode(MediaText))
	w.uintvar(uint64(len(h.buf)))
	w.uintvar(uint64(len(euckr)))
	w.bytes(h.buf)
	w.bytes([]byte(euckr))
	// Image with Content-Disposition filename and a quoted Content-ID.
	h = &writer{}
	h.withLength(func(v *writer) { v.shortInteger(mediaCode(MediaJPEG)); v.octet(paramNameDep); v.text("name.jpg") })
	h.octet(partContentID)
	h.quoted("<img1>")
	h.octet(partContentDisposition)
	h.withLength(func(v *writer) { v.octet(0x81); v.octet(paramFilename); v.text("dir/file.jpg") })
	w.uintvar(uint64(len(h.buf)))
	w.uintvar(3)
	w.bytes(h.buf)
	w.bytes([]byte{1, 2, 3})
	// A nested multipart/alternative holding one UTF-8 text.
	inner := &writer{}
	inner.uintvar(1)
	ih := &writer{}
	ih.withLength(func(v *writer) { v.text("text/plain"); v.bytes([]byte("charset\x00utf-8\x00")) })
	inner.uintvar(uint64(len(ih.buf)))
	inner.uintvar(2)
	inner.bytes(ih.buf)
	inner.bytes([]byte("ok"))
	h = &writer{}
	h.shortInteger(mediaCode(MediaAlternative))
	w.uintvar(uint64(len(h.buf)))
	w.uintvar(uint64(len(inner.buf)))
	w.bytes(h.buf)
	w.bytes(inner.buf)
	return w.buf
}

func TestDecodeRetrieveConfMixed(t *testing.T) {
	m, err := DecodeRetrieveConf(mixedPDU(t))
	if err != nil {
		t.Fatal(err)
	}
	if m.From != "+821055556666" || m.MessageID != "MID1" || m.Subject != "한글 문자" || m.RetrieveStatus != ResponseOK {
		t.Errorf("headers: %+v", m)
	}
	if len(m.To) != 1 || len(m.Cc) != 1 || m.Cc[0] != "01077778888" {
		t.Errorf("addresses: %v %v", m.To, m.Cc)
	}
	if len(m.Parts) != 3 {
		t.Fatalf("parts: %d", len(m.Parts))
	}
	if m.Parts[0].Text() != "한글 문자" {
		t.Errorf("euc-kr text: %q", m.Parts[0].Text())
	}
	if p := m.Parts[1]; p.DisplayName() != "file.jpg" || p.Name != "name.jpg" || p.ContentID != "<img1>" {
		t.Errorf("image: %+v", p)
	}
	if p := m.Parts[2]; p.Text() != "ok" || p.Charset != charsetUTF8 {
		t.Errorf("nested: %+v", p)
	}
}

func TestDecodeRetrieveConfTruncated(t *testing.T) {
	pdu := mixedPDU(t)
	for i := 0; i < len(pdu); i++ {
		// Must not panic; most cuts are errors.
		_, _ = DecodeRetrieveConf(pdu[:i])
	}
	if _, err := DecodeRetrieveConf([]byte{fieldMessageType, TypeSendConf}); err == nil {
		t.Error("send-conf accepted as retrieve-conf")
	}
}

func TestDecodeSendConf(t *testing.T) {
	ok := []byte{0x8C, 0x81, 0x98, 'T', '1', 0, 0x8D, 0x92, 0x92, 0x80, 0x8B, 'M', 'I', 'D', 0}
	c, err := DecodeSendConf(ok)
	if err != nil || !c.OK() || c.MessageID != "MID" || c.TransactionID != "T1" {
		t.Fatalf("ok: %+v %v", c, err)
	}
	denied := []byte{0x8C, 0x81, 0x98, 'T', 0, 0x8D, 0x92, 0x92, 0x82, 0x93, 'n', 'o', 0}
	c, err = DecodeSendConf(denied)
	if err != nil || c.OK() || c.ResponseStatus != ResponseErrorServiceDenied || c.ResponseText != "no" || c.MessageID != "" {
		t.Fatalf("denied: %+v %v", c, err)
	}
	if _, err := DecodeSendConf([]byte{0x8C, 0x84}); err == nil {
		t.Error("retrieve-conf accepted as send-conf")
	}
}

func TestAcks(t *testing.T) {
	if got := hex.EncodeToString(ComposeNotifyRespInd("T1", StatusRetrieved)); got != "8c83985431008d9295819181" {
		t.Errorf("notifyresp: %s", got)
	}
	if got := hex.EncodeToString(ComposeAcknowledgeInd("T1")); got != "8c85985431008d929181" {
		t.Errorf("acknowledge: %s", got)
	}
}

func TestAddress(t *testing.T) {
	if got := EncodeAddress("+82 10-1234-5678"); got != "+821012345678/TYPE=PLMN" {
		t.Error(got)
	}
	if got := EncodeAddress("a@b.c"); got != "a@b.c" {
		t.Error(got)
	}
	if got := DecodeAddress("01012345678/type=plmn"); got != "01012345678" {
		t.Error(got)
	}
}

func TestChooseKind(t *testing.T) {
	long := strings.Repeat("가", 70*11)
	for _, c := range []struct {
		req  *pb.ChooseKindRequest
		kind pb.MessageKind
		err  bool
	}{
		{&pb.ChooseKindRequest{Recipients: 1, Body: "hi"}, pb.MessageKind_MESSAGE_KIND_SMS, false},
		{&pb.ChooseKindRequest{Recipients: 2, Body: "hi", MmsAvailable: true}, pb.MessageKind_MESSAGE_KIND_MMS, false},
		{&pb.ChooseKindRequest{Recipients: 2, Body: "hi"}, pb.MessageKind_MESSAGE_KIND_MMS, true},
		{&pb.ChooseKindRequest{Recipients: 1, Attachments: 1, MmsAvailable: true}, pb.MessageKind_MESSAGE_KIND_MMS, false},
		{&pb.ChooseKindRequest{Recipients: 1, Body: "x", Subject: "s", MmsAvailable: true}, pb.MessageKind_MESSAGE_KIND_MMS, false},
		{&pb.ChooseKindRequest{Recipients: 1, Body: long, MmsAvailable: true}, pb.MessageKind_MESSAGE_KIND_MMS, false},
		{&pb.ChooseKindRequest{Recipients: 1, Body: long}, pb.MessageKind_MESSAGE_KIND_SMS, true},
		{&pb.ChooseKindRequest{Recipients: 0, Body: "x"}, 0, true},
		{&pb.ChooseKindRequest{Recipients: 21, Body: "x", MmsAvailable: true}, 0, true},
		{&pb.ChooseKindRequest{Recipients: 1, Body: " "}, 0, true},
	} {
		got := ChooseKind(c.req)
		if got.Kind != c.kind || (got.Error != "") != c.err {
			t.Errorf("%v: %v", c.req, got)
		}
	}
}

func TestBudget(t *testing.T) {
	limits := &pb.MmsState{MaxMessageBytes: 1048576, MaxAttachments: 5}
	b := Budget(&pb.MmsBudgetRequest{Limits: limits, Body: "hi", Recipients: 1, NewImages: 2})
	if !b.Fits || b.Error != "" || b.AttachmentsLeft != 5 || b.BytesPerNewImage < 500_000 || b.BytesPerNewImage > 524288 {
		t.Fatalf("two images: %v", b)
	}
	// Two images at the budget compose under the limit.
	img := make([]byte, b.BytesPerNewImage)
	pdu, _ := ComposeSendReq(&SendReq{To: []string{"01012345678"}, Text: "hi", Attachments: []Attachment{
		{ContentType: MediaJPEG, Name: strings.Repeat("n", 55) + ".jpg", Data: img},
		{ContentType: MediaJPEG, Name: strings.Repeat("m", 55) + ".jpg", Data: img}}})
	if len(pdu) > 1048576 {
		t.Errorf("composed %d over the limit", len(pdu))
	}
	b = Budget(&pb.MmsBudgetRequest{Limits: limits, Recipients: 1, AttachmentSizes: []int64{1, 1, 1, 1, 1}, NewImages: 1})
	if b.Error == "" || b.AttachmentsLeft != 0 || b.BytesPerNewImage != 0 || !b.Fits {
		t.Errorf("sixth: %v", b)
	}
	// Exactly full: no room for a new image is an error, not "no limit".
	room := Budget(&pb.MmsBudgetRequest{Limits: limits, Recipients: 1, AttachmentSizes: []int64{0}, NewImages: 1}).BytesPerNewImage
	b = Budget(&pb.MmsBudgetRequest{Limits: limits, Recipients: 1, AttachmentSizes: []int64{room}, NewImages: 1})
	if b.Error == "" || b.BytesPerNewImage != 0 {
		t.Errorf("full: %v", b)
	}
	b = Budget(&pb.MmsBudgetRequest{Limits: limits, Recipients: 1, AttachmentSizes: []int64{1048576}})
	if b.Fits || !strings.Contains(b.Error, "Too large") {
		t.Errorf("too large: %v", b)
	}
	b = Budget(&pb.MmsBudgetRequest{Limits: limits, Recipients: 1, Body: strings.Repeat("가", 1001)})
	if b.Fits || b.Error == "" {
		t.Errorf("text: %v", b)
	}
}

func TestParticipants(t *testing.T) {
	if got := Participants("+821011112222", []string{"01033334444"}, nil, nil); strings.Join(got, ",") != "+821011112222" {
		t.Errorf("one to, no own: %v", got)
	}
	got := Participants("01011112222", []string{"+821033334444", "01055556666"}, []string{"010-1111-2222"}, []string{"+821033334444"})
	if strings.Join(got, ",") != "01011112222,01055556666" {
		t.Errorf("group: %v", got)
	}
	got = Participants("01011112222", []string{"01033334444", "01055556666"}, nil, nil)
	if len(got) != 3 {
		t.Errorf("group, no own: %v", got)
	}
}

func TestPlans(t *testing.T) {
	now := time.Unix(1_800_000_100, 0)
	m, _ := DecodeRetrieveConf(mixedPDU(t))
	plan := InboxPlan(m, 1000, []string{"01012345678"}, 1, "http://x/y", 7, now)
	if plan.MessageType != TypeRetrieveConf || plan.Box != BoxInbox || plan.ReplaceId != 7 || plan.DateS != now.Unix() ||
		plan.Subject != "한글 문자" || plan.SubjectCharset != charsetUTF8 || len(plan.Addresses) != 3 || len(plan.Parts) != 3 {
		t.Fatalf("inbox: %v", plan)
	}
	if strings.Join(plan.ThreadAddresses, ",") != "+821055556666,01077778888" {
		t.Errorf("thread: %v", plan.ThreadAddresses)
	}
	if plan.Parts[0].Text != "한글 문자" || plan.Parts[0].Data != nil || plan.Parts[1].Data == nil {
		t.Errorf("parts: %v", plan.Parts)
	}
	req := sendReq()
	out := OutboxPlan(req, 500, 1, now)
	if out.Box != BoxOutbox || out.MessageType != TypeSendReq || !out.Read || len(out.Parts) != 3 ||
		len(out.ThreadAddresses) != 3 || out.Addresses[0].Address != InsertAddressToken {
		t.Errorf("outbox: %v", out)
	}
}

func TestStatus(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		m        *pb.SmsMessage
		delivery pb.Delivery
		download pb.MmsDownload
	}{
		{&pb.SmsMessage{MmsPending: true, Box: 1}, pb.Delivery_DELIVERY_RECEIVED, pb.MmsDownload_MMS_DOWNLOAD_PENDING},
		{&pb.SmsMessage{MmsPending: true, Box: 1, RawStatus: 0x81}, pb.Delivery_DELIVERY_RECEIVED, pb.MmsDownload_MMS_DOWNLOAD_DOWNLOADING},
		{&pb.SmsMessage{MmsPending: true, Box: 1, MmsStatus: 0xE0}, pb.Delivery_DELIVERY_RECEIVED, pb.MmsDownload_MMS_DOWNLOAD_FAILED},
		{&pb.SmsMessage{MmsPending: true, Box: 1, MmsExpiryMs: now.UnixMilli() - 1}, pb.Delivery_DELIVERY_RECEIVED, pb.MmsDownload_MMS_DOWNLOAD_EXPIRED},
		{&pb.SmsMessage{Box: 4}, pb.Delivery_DELIVERY_SENDING, 0},
		{&pb.SmsMessage{Box: 4, MmsStatus: 0x82}, pb.Delivery_DELIVERY_FAILED, 0},
		{&pb.SmsMessage{Box: 2, MmsStatus: 0x80}, pb.Delivery_DELIVERY_SENT, 0},
		{&pb.SmsMessage{Box: 1}, pb.Delivery_DELIVERY_RECEIVED, 0},
	} {
		if d, l := Delivery(c.m), Download(c.m, now); d != c.delivery || l != c.download {
			t.Errorf("%v: %v %v", c.m, d, l)
		}
	}
	parts := []*pb.MmsPart{{ContentType: "image/jpeg"}, {ContentType: "image/png"}, {ContentType: "application/smil"}}
	if Snippet(parts) != "2 Photos" || Snippet(parts[:1]) != "Photo" || Snippet([]*pb.MmsPart{{ContentType: "text/x-vcard"}}) != "Attachment" {
		t.Error("snippet")
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"../../a.jpg": "a.jpg", `c:\x\b.png`: "b.png", "a\x00b\nc": "abc", "..": "", strings.Repeat("가", 50): strings.Repeat("가", 33),
	} {
		if got := CleanName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
