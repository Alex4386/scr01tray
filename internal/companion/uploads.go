//go:build companion

package companion

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Upload limits: per attachment, per session, and how long one is kept.
const (
	uploadMaxBytes      = 2 << 20
	uploadMaxPerSession = 10
	uploadMaxSession    = 16 << 20
	uploadKeep          = 30 * time.Minute
)

var (
	errUploadTooLarge = errors.New("The attachment is over 2 MB")
	errUploadsFull    = errors.New("Too many attachments uploaded: send or wait 30 minutes")
	errUploadMissing  = errors.New("The attachment is gone: add it again")
)

// uploads keeps attachments sent ahead of SendMessage, in dir/<session>/<id>, scoped to
// the session that uploaded them (by a hash of its token, never the token itself).
type uploads struct {
	mu    sync.Mutex
	dir   string
	items map[string]*upload
	now   func() time.Time
}

type upload struct {
	session     string
	contentType string
	name        string
	size        int64
	path        string
	expires     time.Time
}

func newUploads(dir string) *uploads {
	u := &uploads{dir: dir, items: map[string]*upload{}, now: time.Now}
	if dir != "" {
		// Nothing survives a restart: the ids were in memory.
		_ = os.RemoveAll(dir)
	}
	return u
}

func sessionKey(token string) string {
	sum := sha256.Sum256([]byte("upload:" + token))
	return hex.EncodeToString(sum[:8])
}

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// expire drops what is past its time. u is locked.
func (u *uploads) expire() {
	now := u.now()
	for id, item := range u.items {
		if now.After(item.expires) {
			_ = os.Remove(item.path)
			delete(u.items, id)
		}
	}
}

// reserve checks the session's limits for an upload of size bytes.
func (u *uploads) reserve(session string, size int64) error {
	if size <= 0 || size > uploadMaxBytes {
		return errUploadTooLarge
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.expire()
	count, total := 0, int64(0)
	for _, item := range u.items {
		if item.session == session {
			count++
			total += item.size
		}
	}
	if count >= uploadMaxPerSession || total+size > uploadMaxSession {
		return errUploadsFull
	}
	return nil
}

// add keeps data as a new upload and answers its id and expiry.
func (u *uploads) add(session, contentType, name string, data []byte) (string, time.Time, error) {
	if err := u.reserve(session, int64(len(data))); err != nil {
		return "", time.Time{}, err
	}
	id := randomID()
	item := &upload{session: session, contentType: contentType, name: name, size: int64(len(data)), expires: u.now().Add(uploadKeep)}
	if u.dir != "" {
		dir := filepath.Join(u.dir, session)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", time.Time{}, err
		}
		item.path = filepath.Join(dir, id)
		if err := os.WriteFile(item.path, data, 0o600); err != nil {
			return "", time.Time{}, err
		}
	}
	u.mu.Lock()
	u.items[id] = item
	u.mu.Unlock()
	return id, item.expires, nil
}

// get reads an upload of this session.
func (u *uploads) get(session, id string) (contentType, name string, data []byte, err error) {
	u.mu.Lock()
	u.expire()
	item, ok := u.items[id]
	u.mu.Unlock()
	if !ok || item.session != session || item.path == "" {
		return "", "", nil, errUploadMissing
	}
	data, err = os.ReadFile(item.path)
	if err != nil {
		return "", "", nil, errUploadMissing
	}
	return item.contentType, item.name, data, nil
}

// remove drops uploads after a send used them.
func (u *uploads) remove(ids ...string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, id := range ids {
		if item, ok := u.items[id]; ok {
			_ = os.Remove(item.path)
			delete(u.items, id)
		}
	}
}
