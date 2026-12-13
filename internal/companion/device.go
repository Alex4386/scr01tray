//go:build companion

package companion

import (
	"context"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/mhs"
	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// PageReader reads the SCR01's web page as a client would (mhs.Fetch).
type PageReader interface {
	Read(ctx context.Context, host, password string, includeInfo bool) (*mhs.Result, error)
	// Close signs out of the page and drops the connection.
	Close()
}

// How often the companion reads while a client watches: it is on the device, so this
// costs no Wi‑Fi. The rarely changing parts, the clients and Android's data count
// less often.
const (
	pageEvery    = time.Second
	infoEvery    = 30
	clientsEvery = 3
	usageEvery   = 10
	// Sent at least this often even with nothing changed but the uptime.
	pageResend = 15 * time.Second
)

// deviceHub reads the page once for every watcher, and only while one watches.
type deviceHub struct {
	server *Server

	mu       sync.Mutex
	watchers map[int]chan *pb.WatchDeviceResponse
	next     int
	latest   *pb.WatchDeviceResponse
	stop     context.CancelFunc
}

func (h *deviceHub) subscribe(host string) (int, <-chan *pb.WatchDeviceResponse) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.watchers == nil {
		h.watchers = map[int]chan *pb.WatchDeviceResponse{}
	}
	ch := make(chan *pb.WatchDeviceResponse, 1)
	if h.latest != nil {
		ch <- h.latest
	}
	h.next++
	h.watchers[h.next] = ch
	if h.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.stop = cancel
		go h.loop(ctx, host)
	}
	return h.next, ch
}

func (h *deviceHub) unsubscribe(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.watchers, id)
	if len(h.watchers) == 0 && h.stop != nil {
		h.stop()
		h.stop = nil
		h.latest = nil
	}
}

// publish hands each watcher the newest reading, dropping one it has not taken yet.
func (h *deviceHub) publish(reading *pb.WatchDeviceResponse) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.latest = reading
	for _, ch := range h.watchers {
		select {
		case <-ch:
		default:
		}
		ch <- reading
	}
}

func (h *deviceHub) loop(ctx context.Context, host string) {
	reader := h.server.config.PageReader
	if reader == nil {
		reader = &mhsReader{}
	}
	defer reader.Close()
	ticker := time.NewTicker(pageEvery)
	defer ticker.Stop()
	var previous *pb.DeviceStatus
	var last *pb.WatchDeviceResponse
	var sentAt time.Time
	var fromAndroid androidReading
	// The page's last usage, for its cycle and limits.
	var pageMonth, pageThreeDays *pb.UsagePeriod
	for reads := 0; ; reads++ {
		changed := h.server.changes.statusChanged()
		includeInfo := reads%infoEvery == 0
		page, pageErr := reader.Read(ctx, host, h.server.signIn.password(), includeInfo)
		if ctx.Err() != nil {
			return
		}
		if pageErr == nil && page.Status.GetMonthlyUsage().GetAvailable() {
			pageMonth, pageThreeDays = page.Status.MonthlyUsage, page.Status.ThreeDayUsage
		}
		h.readAndroid(ctx, reads, &fromAndroid, pageMonth, pageThreeDays)

		reading := compose(page, pageErr, previous, includeInfo, fromAndroid, time.Now())
		if !reading.Failed && reading.Status != nil {
			previous = reading.Status
		}
		if last == nil || !sameReading(reading, last) || time.Since(sentAt) >= pageResend {
			h.publish(reading)
			last, sentAt = reading, time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-changed:
			// Android saw something move: read now rather than within the second.
		}
	}
}

// readAndroid reads Android's side: the status every time, the clients and the data
// count every few reads. A part that fails keeps its last reading.
func (h *deviceHub) readAndroid(ctx context.Context, reads int, into *androidReading, month, threeDays *pb.UsagePeriod) {
	source := h.server.config.Source
	if status, err := source.Status(ctx); err == nil {
		into.status = status
	}
	if clients, ok := source.(ClientsSource); ok && reads%clientsEvery == 0 {
		if list, err := clients.Clients(ctx); err == nil && (list.Neighbours || len(list.Devices) > 0) {
			into.clients = list
		}
	}
	if usage, ok := source.(UsageSource); ok && reads%usageEvery == 0 {
		now := time.Now()
		cycle, three, today, yesterday, label := model.UsageWindows(month, now)
		var windows []*pb.UsageWindowRequest
		for _, w := range [][2]time.Time{cycle, three, today, yesterday} {
			windows = append(windows, &pb.UsageWindowRequest{StartMs: w[0].UnixMilli(), EndMs: w[1].UnixMilli()})
		}
		if bytes, err := usage.Usage(ctx, windows); err == nil && len(bytes) == 4 {
			into.monthly, into.threeDay = model.AndroidUsage(bytes[0], bytes[1], bytes[2], bytes[3], label, month, threeDays, now)
		}
	}
}

// sameReading compares two readings but for the uptime, which moves every second.
func sameReading(a, b *pb.WatchDeviceResponse) bool {
	strip := func(r *pb.WatchDeviceResponse) *pb.WatchDeviceResponse {
		c := proto.Clone(r).(*pb.WatchDeviceResponse)
		if c.Status != nil {
			c.Status.UptimeSeconds = nil
		}
		return c
	}
	return proto.Equal(strip(a), strip(b))
}

// WatchDevice streams the web page's readings, read on the device.
func (s *Server) WatchDevice(_ *pb.WatchDeviceRequest, stream grpc.ServerStreamingServer[pb.WatchDeviceResponse]) error {
	ctx := stream.Context()
	id, readings := s.device.subscribe(localHost(ctx))
	defer s.device.unsubscribe(id)
	for {
		select {
		case <-ctx.Done():
			return nil
		case reading := <-readings:
			if err := stream.Send(reading); err != nil {
				return err
			}
		}
	}
}

// mhsReader reads the page with the same client the apps use, at the first of
// pageBases that answers, kept while it does.
type mhsReader struct {
	client *mhs.Client
	host   string
	base   int
}

func (r *mhsReader) Read(ctx context.Context, host, password string, includeInfo bool) (*mhs.Result, error) {
	bases := pageBases(host)
	if r.host != host {
		r.Close()
		r.host, r.base = host, 0
	}
	var result *mhs.Result
	var err error
	for tries := 0; tries < len(bases); tries++ {
		if r.client == nil {
			client, newErr := mhs.New(bases[r.base])
			if newErr != nil {
				return nil, newErr
			}
			r.client = client
		}
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		result, err = r.client.Fetch(readCtx, password, includeInfo, time.Now())
		cancel()
		if !unreachable(err) {
			return result, err
		}
		r.Close()
		r.base = (r.base + 1) % len(bases)
	}
	return result, err
}

func (r *mhsReader) Close() {
	if r.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.client.SignOut(ctx)
	r.client.Close()
	r.client = nil
}
