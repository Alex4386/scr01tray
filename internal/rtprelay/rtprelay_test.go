package rtprelay

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	var buffer bytes.Buffer
	w := NewWriter(&buffer)
	if err := w.Write(KindUplink, 1232, []byte{0xF0, 0x7C}); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(KindMediaOn, 0, nil); err != nil {
		t.Fatal(err)
	}
	first, err := ReadFrame(&buffer)
	if err != nil || first.Kind != KindUplink || first.Port != 1232 || !bytes.Equal(first.Payload, []byte{0xF0, 0x7C}) {
		t.Fatalf("%+v %v", first, err)
	}
	second, err := ReadFrame(&buffer)
	if err != nil || second.Kind != KindMediaOn || len(second.Payload) != 0 {
		t.Fatalf("%+v %v", second, err)
	}
	if _, err := ReadFrame(&buffer); err != io.EOF {
		t.Errorf("end: %v", err)
	}
}

func TestOversizeFrameRefused(t *testing.T) {
	if err := NewWriter(io.Discard).Write(KindPacket, 1, make([]byte, MaxPayload+1)); err == nil {
		t.Error("oversize frame written")
	}
	header := []byte{KindPacket, 0, 1, 0x10, 0}
	if _, err := ReadFrame(bytes.NewReader(header)); err == nil {
		t.Error("oversize frame read")
	}
}

func TestHello(t *testing.T) {
	h := Hello{Armed: true, ResetProp: true, IMSPid: "812"}
	if got := ParseHello(h.Encode()); got != h {
		t.Errorf("%+v", got)
	}
}

// fakeHelper is a helper on the far side of two pipes.
func fakeHelper(t *testing.T) (*Client, *Writer, io.Reader) {
	t.Helper()
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	client := NewClient(stdinW, stdoutR)
	t.Cleanup(func() { _ = stdoutW.Close(); _ = client.Close() })
	return client, NewWriter(stdoutW), stdinR
}

func TestClientOverPipes(t *testing.T) {
	client, out, in := fakeHelper(t)
	go func() {
		_ = client.KeepAlive([]byte{1})
		_ = client.Uplink(1234, []byte{2, 3})
		_ = client.MediaOn()
		_ = client.MediaOff()
		_ = client.Arm()
		_ = client.Disarm()
	}()
	want := []Frame{{KindKeepAlive, 0, []byte{1}}, {KindUplink, 1234, []byte{2, 3}}, {KindMediaOn, 0, nil},
		{KindMediaOff, 0, nil}, {KindArm, 0, nil}, {KindDisarm, 0, nil}}
	for _, w := range want {
		got, err := ReadFrame(in)
		if err != nil || got.Kind != w.Kind || got.Port != w.Port || !bytes.Equal(got.Payload, w.Payload) {
			t.Fatalf("want %+v, got %+v %v", w, got, err)
		}
	}

	_ = out.Write(KindHello, 0, Hello{Armed: true}.Encode())
	event := <-client.Events()
	if event.Kind != KindHello || !ParseHello(event.Payload).Armed {
		t.Fatalf("%+v", event)
	}

	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFrame(in); err != io.EOF {
		t.Errorf("stdin after Close: %v", err)
	}
}

func TestClientDropsPacketsButKeepsState(t *testing.T) {
	client, out, _ := fakeHelper(t)
	stdout := out.w.(*io.PipeWriter)
	for i := 0; i < 300; i++ {
		_ = out.Write(KindPacket, 1230, []byte{byte(i)})
	}
	sent := make(chan struct{})
	go func() {
		_ = out.Write(KindProp, 0, []byte{1})
		_ = stdout.Close()
		close(sent)
	}()
	packets := 0
	var last Event
	for event := range client.Events() {
		if event.Kind == KindPacket {
			packets++
		}
		last = event
	}
	<-sent
	// 256 fit the channel; the frame the reader holds as the loop starts reading
	// may find room too.
	if packets < 256 || packets > 257 || last.Kind != KindProp || last.Payload[0] != 1 {
		t.Fatalf("%d packets, last %+v", packets, last)
	}
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed")
	}
}

func TestErrnoName(t *testing.T) {
	addr := &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 1230}
	err := &net.OpError{Op: "write", Net: "udp", Addr: addr, Err: os.NewSyscallError("sendto", syscall.ENETUNREACH)}
	if got := ErrnoName(err); got != "ENETUNREACH" {
		t.Errorf("%q", got)
	}
	if got := ErrnoName(errors.New("write udp [2001:db8::1]:1230")); got != "failed" {
		t.Errorf("%q", got)
	}
	if got := ErrnoName(syscall.Errno(200)); got != "errno 200" {
		t.Errorf("%q", got)
	}
}
