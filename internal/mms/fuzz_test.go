package mms

import "testing"

// The PDUs come from the network: none of the decoders may panic. Seeds run with
// go test; `go test -fuzz FuzzDecodeRetrieveConf ./internal/mms` explores on demand.

func FuzzDecodeRetrieveConf(f *testing.F) {
	pdu, _ := ComposeSendReq(sendReq())
	f.Add(asRetrieveConf(pdu))
	f.Add([]byte{0x8C, 0x84, 0x84, 0x1F, 0xFF, 0xFF, 0xFF, 0x0F})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeRetrieveConf(data)
	})
}

func FuzzDecodeSendConf(f *testing.F) {
	f.Add([]byte{0x8C, 0x81, 0x98, 'T', 0, 0x92, 0x80, 0x8B, 'M', 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeSendConf(data)
	})
}

func FuzzDecodeNotificationInd(f *testing.F) {
	f.Add([]byte{0x8C, 0x82, 0x98, 'T', 0, 0x83, 'h', 0, 0x88, 3, 0x81, 1, 60})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeNotificationInd(data)
	})
}

func FuzzReader(f *testing.F) {
	f.Add([]byte{0x1F, 0x81, 0x00, 0x03, 'a', 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		r := &reader{data: data}
		_, _ = r.contentType()
		r = &reader{data: data}
		_, _ = r.encodedString()
		r = &reader{data: data}
		_ = readMultipart(r, &[]Part{}, 0)
	})
}
