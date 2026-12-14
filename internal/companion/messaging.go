//go:build companion

package companion

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// messagingFile, in the data dir, keeps the messaging settings.
const messagingFile = "messaging.pb"

// MessagingStore keeps the messaging settings (Enable SMS). Off by default. It
// outlives servers.
type MessagingStore struct {
	mu     sync.Mutex
	path   string
	s      *pb.MessagingSettings
	hooks  map[int]func()
	nextID int
}

// NewMessagingStore loads the settings from dataDir, or starts with everything off.
func NewMessagingStore(dataDir string) *MessagingStore {
	m := &MessagingStore{s: &pb.MessagingSettings{}, hooks: map[int]func(){}}
	if dataDir == "" {
		return m
	}
	m.path = filepath.Join(dataDir, messagingFile)
	if data, err := os.ReadFile(m.path); err == nil {
		loaded := &pb.MessagingSettings{}
		if proto.Unmarshal(data, loaded) == nil {
			m.s = loaded
		}
	}
	return m
}

// Get is a copy of the settings; all off on a nil store.
func (m *MessagingStore) Get() *pb.MessagingSettings {
	if m == nil {
		return &pb.MessagingSettings{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return proto.Clone(m.s).(*pb.MessagingSettings)
}

// Set saves the settings and tells the subscribers.
func (m *MessagingStore) Set(settings *pb.MessagingSettings) (*pb.MessagingSettings, error) {
	if settings == nil {
		settings = &pb.MessagingSettings{}
	}
	settings = proto.Clone(settings).(*pb.MessagingSettings)
	m.mu.Lock()
	if m.path != "" {
		data, err := proto.Marshal(settings)
		if err == nil {
			err = writeFileAtomic(m.path, data)
		}
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	m.s = settings
	hooks := make([]func(), 0, len(m.hooks))
	for _, hook := range m.hooks {
		hooks = append(hooks, hook)
	}
	m.mu.Unlock()
	for _, hook := range hooks {
		hook()
	}
	return proto.Clone(settings).(*pb.MessagingSettings), nil
}

// Subscribe calls hook after each Set, until the returned func is called.
func (m *MessagingStore) Subscribe(hook func()) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextID
	m.nextID++
	m.hooks[id] = hook
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.hooks, id)
	}
}

// MessagingConfig is what Messaging needs.
type MessagingConfig struct {
	Store *MessagingStore
	// Host is the app's SMS side. Nil: messaging is not served.
	Host MessageHost
	// Package is the companion's package, the SMS app when it holds the role.
	Package string
	Root    func(context.Context) bool
	// Shell runs root commands for the device steps (Enable SMS).
	Shell Shell
	// RoleRefresh flips the app's RoleRefresh alias, so the role list is read again.
	RoleRefresh func(context.Context) error
}

// Messaging is the companion as the SCR01's SMS app: the setting, the device steps
// behind it (run from the call audio engine's pass) and the state clients see.
type Messaging struct {
	cfg   MessagingConfig
	setup *smsSetup

	mu           sync.Mutex
	setupRunning bool
	detail       string
	smsOverIMS   bool
	// undoing: Enable SMS was turned off and the steps before the overlay are not
	// all undone yet, so the SMS overlay stays until they are.
	undoing bool
	recheck func()
}

// NewMessaging makes the messaging side. Its device steps run only through
// AfterSetup, from the call audio engine (root build).
func NewMessaging(cfg MessagingConfig) *Messaging {
	if cfg.Store == nil {
		cfg.Store = NewMessagingStore("")
	}
	if cfg.Root == nil {
		cfg.Root = HasRoot
	}
	m := &Messaging{cfg: cfg}
	m.setup = &smsSetup{
		shell: cfg.Shell, pkg: cfg.Package, roleRefresh: cfg.RoleRefresh,
		held: func(ctx context.Context) bool {
			state, err := m.hostState(ctx)
			return err == nil && state.GetRoleHeld()
		},
		roleAvailable: func(ctx context.Context) bool {
			state, err := m.hostState(ctx)
			return err == nil && state.GetRoleAvailable()
		},
	}
	return m
}

// SetRecheck is what runs a setup pass soon (the call audio engine's Recheck).
func (m *Messaging) SetRecheck(recheck func()) {
	m.mu.Lock()
	m.recheck = recheck
	m.mu.Unlock()
}

func (m *Messaging) runRecheck() {
	m.mu.Lock()
	recheck := m.recheck
	m.mu.Unlock()
	if recheck != nil {
		recheck()
	}
}

// Changed says Android's default SMS app or role changed: a pass checks again.
func (m *Messaging) Changed() {
	if m.cfg.Store.Get().GetEnabled() {
		m.runRecheck()
	}
}

func (m *Messaging) hostState(ctx context.Context) (*pb.HostMessagingStateResponse, error) {
	if m.cfg.Host == nil {
		return nil, status.Error(codes.Unimplemented, "messaging is not served")
	}
	return m.cfg.Host.State(ctx)
}

// Mode says who holds the SMS role, from the app's state.
func messagingMode(state *pb.HostMessagingStateResponse, pkg string) pb.MessagingMode {
	switch {
	case state == nil:
		return pb.MessagingMode_MESSAGING_MODE_UNSPECIFIED
	case !state.SmsCapable && !state.RoleAvailable:
		return pb.MessagingMode_MESSAGING_MODE_UNAVAILABLE
	case state.RoleHeld || (pkg != "" && state.DefaultPackage == pkg):
		return pb.MessagingMode_MESSAGING_MODE_COMPANION
	case state.DefaultPackage == "":
		return pb.MessagingMode_MESSAGING_MODE_NONE
	}
	return pb.MessagingMode_MESSAGING_MODE_OTHER_APP
}

// State is what clients and the companion screen see.
func (m *Messaging) State(ctx context.Context) *pb.MessagingState {
	settings := m.cfg.Store.Get()
	state := &pb.MessagingState{Settings: settings, Root: m.cfg.Root(ctx)}
	m.mu.Lock()
	state.SetupRunning, state.Detail, state.SmsOverIms = m.setupRunning, m.detail, m.smsOverIMS
	m.mu.Unlock()
	host, err := m.hostState(ctx)
	if err != nil {
		state.Mode = pb.MessagingMode_MESSAGING_MODE_UNAVAILABLE
		if state.Detail == "" {
			state.Detail = "Couldn't read the SCR01's SMS state"
		}
		return state
	}
	state.Mode = messagingMode(host, m.cfg.Package)
	state.DefaultPackage = host.DefaultPackage
	state.SmsCapable = host.SmsCapable
	state.RoleAvailable = host.RoleAvailable
	state.MissingPermissions = host.MissingPermissions
	state.SmsFormat = host.SmsFormat
	if state.SmsFormat == "" {
		state.SmsFormat = "3gpp"
	}
	sendGranted := true
	for _, missing := range host.MissingPermissions {
		if missing == "SEND_SMS" {
			sendGranted = false
		}
	}
	state.CanSend = host.SmsCapable && sendGranted
	state.CanMarkRead = state.Mode == pb.MessagingMode_MESSAGING_MODE_COMPANION
	if state.Detail == "" {
		switch {
		case state.Mode == pb.MessagingMode_MESSAGING_MODE_UNAVAILABLE:
			state.Detail = "SMS is not turned on on the SCR01"
		case !state.CanSend && host.SmsCapable:
			state.Detail = "The companion can't send SMS: it needs the SEND_SMS permission"
		}
	}
	return state
}

// Set saves the settings. Turning Enable SMS on needs root.
func (m *Messaging) Set(ctx context.Context, settings *pb.MessagingSettings) (*pb.MessagingState, error) {
	if settings.GetEnabled() && !m.cfg.Root(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "Needs root on the SCR01")
	}
	was := m.cfg.Store.Get().GetEnabled()
	m.mu.Lock()
	if was && !settings.GetEnabled() {
		// The role, permissions and IMS go back before the overlay does.
		m.undoing = true
	}
	if settings.GetEnabled() {
		m.undoing = false
	}
	m.mu.Unlock()
	if _, err := m.cfg.Store.Set(settings); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	m.runRecheck()
	return m.State(ctx), nil
}

// WantSMS says which overlay variant the voice setup binds: the SMS one while
// Enable SMS is on, and while turning it off has steps left before the overlay.
func (m *Messaging) WantSMS() bool {
	if m == nil {
		return false
	}
	if m.cfg.Store.Get().GetEnabled() {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.undoing
}

// AfterSetup runs the SMS steps, right after the voice setup in the call audio
// engine's pass, while the phone is idle. overlayDetail is why the voice setup
// did not bind the SMS overlay, when it did not.
func (m *Messaging) AfterSetup(ctx context.Context, idle func() bool, voiceOK bool, overlayDetail string) {
	if m == nil || m.cfg.Shell == nil {
		return
	}
	enabled := m.cfg.Store.Get().GetEnabled()
	m.mu.Lock()
	undoing := m.undoing
	m.setupRunning = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.setupRunning = false
		m.mu.Unlock()
	}()

	if enabled {
		ready, detail, overIMS := m.setup.on(ctx, idle, voiceOK)
		if !ready && overlayDetail != "" {
			detail = overlayDetail
		}
		m.mu.Lock()
		m.detail, m.smsOverIMS = detail, overIMS
		m.mu.Unlock()
		return
	}
	result := m.setup.off(ctx, idle, undoing)
	m.mu.Lock()
	m.smsOverIMS = false
	m.detail = result.detail
	stillUndoing := result.beforeOverlayLeft
	changed := m.undoing != stillUndoing
	m.undoing = stillUndoing
	m.mu.Unlock()
	if changed && !stillUndoing {
		// The overlay goes back to voice only on the next pass.
		m.runRecheck()
	}
}
