//go:build companion

package companion

import (
	"context"
	"sync"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Which clients are in the foreground with a live calls stream: those are not pushed a
// ringing call, since the stream already shows it (iOS reports its scene phase).
//
// A client counts as in the foreground only while a WatchCalls stream of its client_id
// is live, its last report says foreground, that report came from the same session as
// the stream, the session is still open, the report is younger than foregroundValid,
// and that session is the one that registered the client's push target (or no open
// session registered one). Anything else pushes: a wrong "foreground" costs a missed
// ring, a wrong "background" only a second CallKit report that the iPhone's UUID dedupe
// absorbs. Only a signed-in client can report, and a report counts only from the
// session that owns the id's push target, so one client can't silence another's
// pushes by opening a stream with its id.

// foregroundValid is how long a foreground report holds; the client renews it every
// 15 s. Bounds the bad case where the background report is lost (an iPhone that lost
// the network while in the foreground keeps a half-open stream until the keepalive,
// 1 min + 20 s, drops it). A var for tests.
var foregroundValid = 45 * time.Second

const (
	// Reports for ids with no live stream are kept this long at most.
	clientReportKeep = 10 * time.Minute
	// At most this many reports; the oldest goes first.
	maxClientReports = 64
)

type clientStates struct {
	now func() time.Time
	// isOpen says whether a session is still signed in (sessions.isOpen); nil: always.
	isOpen func(token string) bool
	// owns says whether a session may speak for a client id: it registered the id's
	// push target, or no open session did (sessions.ownsClient); nil: always.
	owns func(token, clientID string) bool

	mu       sync.Mutex
	watchers map[*callWatcher]struct{}
	reports  map[string]clientReport // by client_id
}

// callWatcher is one live WatchCalls stream with a client_id.
type callWatcher struct{ clientID, session string }

type clientReport struct {
	session    string
	foreground bool
	at         time.Time
}

func newClientStates(isOpen func(string) bool) *clientStates {
	return &clientStates{
		now: time.Now, isOpen: isOpen,
		watchers: map[*callWatcher]struct{}{}, reports: map[string]clientReport{},
	}
}

// open records a live calls stream. Its foreground flag is the client's state as the
// stream opens: it counts as a report from this session now.
func (c *clientStates) open(clientID, session string, foreground bool) *callWatcher {
	if c == nil {
		return nil
	}
	w := &callWatcher{clientID: clientID, session: session}
	c.mu.Lock()
	c.watchers[w] = struct{}{}
	c.mu.Unlock()
	c.report(clientID, session, foreground)
	return w
}

func (c *clientStates) close(w *callWatcher) {
	if c == nil || w == nil {
		return
	}
	c.mu.Lock()
	delete(c.watchers, w)
	c.mu.Unlock()
}

func (c *clientStates) report(clientID, session string, foreground bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	watched := map[string]bool{}
	for w := range c.watchers {
		watched[w.clientID] = true
	}
	for id, r := range c.reports {
		if !watched[id] && now.Sub(r.at) > clientReportKeep {
			delete(c.reports, id)
		}
	}
	c.reports[clientID] = clientReport{session: session, foreground: foreground, at: now}
	for len(c.reports) > maxClientReports {
		oldest := ""
		for id, r := range c.reports {
			if id != clientID && (oldest == "" || r.at.Before(c.reports[oldest].at)) {
				oldest = id
			}
		}
		delete(c.reports, oldest)
	}
}

// inForeground: see the comment at the top.
func (c *clientStates) inForeground(clientID string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	r, ok := c.reports[clientID]
	live := false
	if ok && r.foreground && r.session != "" && c.now().Sub(r.at) < foregroundValid {
		for w := range c.watchers {
			if w.clientID == clientID && w.session == r.session {
				live = true
				break
			}
		}
	}
	c.mu.Unlock()
	// The session checks outside c.mu: no nested locks.
	return live && (c.isOpen == nil || c.isOpen(r.session)) &&
		(c.owns == nil || c.owns(r.session, clientID))
}

// forgetClosed drops the reports of sessions that are signed out. The sessions are
// checked outside c.mu: no nested locks.
func (c *clientStates) forgetClosed() {
	if c == nil || c.isOpen == nil {
		return
	}
	c.mu.Lock()
	sessions := map[string]bool{}
	for _, r := range c.reports {
		sessions[r.session] = true
	}
	c.mu.Unlock()
	closed := map[string]bool{}
	for session := range sessions {
		if !c.isOpen(session) {
			closed[session] = true
		}
	}
	if len(closed) == 0 {
		return
	}
	c.mu.Lock()
	for id, r := range c.reports {
		if closed[r.session] {
			delete(c.reports, id)
		}
	}
	c.mu.Unlock()
}

// InForeground says whether the client with this id is in the foreground with a live
// calls stream (its ringing calls are not pushed).
func (s *Server) InForeground(clientID string) bool {
	if s == nil {
		return false
	}
	return s.clients.inForeground(clientID)
}

// ReportClientState records the client's foreground or background, for this session.
func (s *Server) ReportClientState(ctx context.Context, request *pb.ReportClientStateRequest) (*pb.ReportClientStateResponse, error) {
	id := request.GetClientId()
	if len(id) == 0 || len(id) > 64 || !printable(id) {
		return nil, status.Error(codes.InvalidArgument, "client_id is 1 to 64 printable characters")
	}
	session, _ := sessionToken(ctx)
	s.clients.report(id, session, request.GetForeground())
	return &pb.ReportClientStateResponse{ValidForMs: foregroundValid.Milliseconds()}, nil
}
