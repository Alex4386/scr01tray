package model

import (
	"crypto/rand"
	"fmt"
	"strings"

	"golang.org/x/text/unicode/norm"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Saved connections (Settings › Connection): which one to use now, and tidying and
// migrating the list. Pure: no network, no Keychain. The app stores the list
// (ConnectionSettings, proto-encoded) and asks these through connection.choose,
// connection.normalize and connection.migrate.

// DefaultRouterAddress is the SCR01's router page as it ships.
const DefaultRouterAddress = "https://192.168.1.1"

// ConnectionSettingsVersion is ConnectionSettings.version in this build.
const ConnectionSettingsVersion = 1

const (
	defaultRouterName    = "Local Network"
	defaultCompanionName = "Remote Companion"
)

// SameWiFiName compares two Wi‑Fi names as a person would read them: trimmed, Unicode
// NFC (an "é" typed one way matches the other), and case-insensitive.
func SameWiFiName(a, b string) bool {
	a, b = cleanWiFiName(a), cleanWiFiName(b)
	return a != "" && strings.EqualFold(a, b)
}

func cleanWiFiName(name string) string {
	return strings.TrimSpace(norm.NFC.String(name))
}

// usable: enabled and its address valid. Others are never chosen.
func usableConnection(c *pb.SavedConnection) bool {
	if !c.GetEnabled() {
		return false
	}
	return validConnectionAddress(c)
}

func validConnectionAddress(c *pb.SavedConnection) bool {
	switch c.GetKind() {
	case pb.ConnectionKind_CONNECTION_KIND_ROUTER:
		_, _, ok := NormalizeAddress(c.GetRouterAddress())
		return ok
	case pb.ConnectionKind_CONNECTION_KIND_COMPANION:
		_, _, _, _, ok := NormalizeCompanionAddress(c.GetCompanionAddress())
		return ok
	}
	return false
}

// namedHere: the Wi‑Fi name can be read and is one of the router entry's names.
func namedHere(c *pb.SavedConnection, wifi *pb.WiFiState) bool {
	if !wifi.GetReadable() || wifi.GetSsid() == "" || len(c.GetWifiNames()) == 0 {
		return false
	}
	for _, name := range c.GetWifiNames() {
		if SameWiFiName(name, wifi.GetSsid()) {
			return true
		}
	}
	return false
}

// elsewhere: the router entry can't be on this network. On cellular only (no local
// link) every router is elsewhere, so nothing is sent to its address over the mobile
// network. A readable Wi‑Fi name that is not one of the entry's names is elsewhere too.
// Not on Wi‑Fi but with a local link (Ethernet, USB tethering) is not: it is probed.
func elsewhere(c *pb.SavedConnection, wifi *pb.WiFiState) bool {
	if !wifi.GetLocalLink() {
		return true
	}
	if wifi.GetReadable() && wifi.GetSsid() != "" && len(c.GetWifiNames()) > 0 {
		return !namedHere(c, wifi)
	}
	return false
}

// ChooseConnection decides which saved connection to use now. The rule, first match wins:
//  1. paused: none (PAUSED).
//  2. Connect Through names a usable entry: that one (a router only when not elsewhere).
//  3. Nothing usable: none (NOTHING_ENABLED).
//  4. The first usable router on one of its Wi‑Fi names (ON_SCR01_WIFI).
//  5. The router in use, live and not elsewhere (ROUTER_IN_USE): kept without a probe.
//  6. Without a usable companion: the first router candidate without Wi‑Fi names
//     (ROUTER_ANY_NETWORK), else one a probe found (ROUTER_ANSWERED), else probe the
//     unprobed ones (NEEDS_PROBE), else none (NOT_ON_SCR01_WIFI).
//  7. With one: a router candidate a probe found (ROUTER_ANSWERED), else probe the
//     unprobed ones (NEEDS_PROBE), else the first usable companion (REMOTE, or
//     ONLY_COMPANION when no router is usable).
//
// With no usable router (Remote Companion App only) no probe is ever asked for.
func ChooseConnection(req *pb.ChooseConnectionRequest) *pb.ChooseConnectionResponse {
	settings := req.GetSettings()
	wifi := req.GetWifi()
	if wifi == nil {
		wifi = &pb.WiFiState{}
	}
	entries := settings.GetConnections()

	resp := &pb.ChooseConnectionResponse{}
	var routers, companions []*pb.SavedConnection
	for _, c := range entries {
		if c.GetKind() == pb.ConnectionKind_CONNECTION_KIND_COMPANION && c.GetEnabled() && !validConnectionAddress(c) {
			resp.CompanionIncomplete = true
		}
		if !usableConnection(c) {
			continue
		}
		switch c.GetKind() {
		case pb.ConnectionKind_CONNECTION_KIND_ROUTER:
			routers = append(routers, c)
			if !wifi.GetReadable() && len(c.GetWifiNames()) > 0 {
				resp.LocationWouldHelp = true
			}
		case pb.ConnectionKind_CONNECTION_KIND_COMPANION:
			companions = append(companions, c)
		}
	}

	pick := func(c *pb.SavedConnection, reason pb.ChoiceReason) *pb.ChooseConnectionResponse {
		resp.ConnectionId = c.GetId()
		resp.Kind = c.GetKind()
		resp.Reason = reason
		return resp
	}
	none := func(reason pb.ChoiceReason) *pb.ChooseConnectionResponse {
		resp.Reason = reason
		return resp
	}

	if req.GetPaused() {
		return none(pb.ChoiceReason_CHOICE_REASON_PAUSED)
	}

	if id := settings.GetSelectedId(); id != "" {
		for _, c := range entries {
			if c.GetId() != id || !usableConnection(c) {
				continue
			}
			if c.GetKind() == pb.ConnectionKind_CONNECTION_KIND_ROUTER && elsewhere(c, wifi) {
				return none(pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI)
			}
			return pick(c, pb.ChoiceReason_CHOICE_REASON_SELECTED)
		}
	}

	if len(routers) == 0 && len(companions) == 0 {
		return none(pb.ChoiceReason_CHOICE_REASON_NOTHING_ENABLED)
	}

	for _, r := range routers {
		if namedHere(r, wifi) {
			return pick(r, pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI)
		}
	}

	if id := req.GetCurrentId(); id != "" && req.GetCurrentLive() {
		for _, r := range routers {
			if r.GetId() == id && !elsewhere(r, wifi) {
				return pick(r, pb.ChoiceReason_CHOICE_REASON_ROUTER_IN_USE)
			}
		}
	}

	probes := map[string]pb.ProbeOutcome{}
	for _, p := range req.GetProbes() {
		probes[p.GetId()] = p.GetOutcome()
	}
	var candidates []*pb.SavedConnection
	for _, r := range routers {
		if !elsewhere(r, wifi) {
			candidates = append(candidates, r)
		}
	}
	answered := func() *pb.SavedConnection {
		for _, c := range candidates {
			if probes[c.GetId()] == pb.ProbeOutcome_PROBE_OUTCOME_SCR01 {
				return c
			}
		}
		return nil
	}
	unprobed := func() []string {
		var ids []string
		for _, c := range candidates {
			if probes[c.GetId()] == pb.ProbeOutcome_PROBE_OUTCOME_UNSPECIFIED {
				ids = append(ids, c.GetId())
			}
		}
		return ids
	}

	if len(companions) == 0 {
		for _, c := range candidates {
			if len(c.GetWifiNames()) == 0 {
				return pick(c, pb.ChoiceReason_CHOICE_REASON_ROUTER_ANY_NETWORK)
			}
		}
		if c := answered(); c != nil {
			return pick(c, pb.ChoiceReason_CHOICE_REASON_ROUTER_ANSWERED)
		}
		if ids := unprobed(); len(ids) > 0 {
			resp.ProbeIds = ids
			return none(pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE)
		}
		return none(pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI)
	}

	if c := answered(); c != nil {
		return pick(c, pb.ChoiceReason_CHOICE_REASON_ROUTER_ANSWERED)
	}
	if ids := unprobed(); len(ids) > 0 {
		resp.ProbeIds = ids
		return none(pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE)
	}
	if len(routers) == 0 {
		return pick(companions[0], pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION)
	}
	return pick(companions[0], pb.ChoiceReason_CHOICE_REASON_REMOTE)
}

// NormalizeConnections tidies the saved connections: a missing id gets a random UUID, a
// missing name "Local Network" / "Remote Companion" (" 2", " 3" for more of a kind),
// addresses are normalized when valid and kept as typed (listed in invalid) when not,
// Wi‑Fi names are trimmed, NFC and without empty or duplicate ones, entries of an
// unknown kind are dropped, and a selected id that names no entry is cleared.
func NormalizeConnections(s *pb.ConnectionSettings) (*pb.ConnectionSettings, []string) {
	out := &pb.ConnectionSettings{Version: ConnectionSettingsVersion}
	var invalid []string
	names := map[string]bool{}
	ids := map[string]bool{}
	for _, c := range s.GetConnections() {
		if c.GetKind() != pb.ConnectionKind_CONNECTION_KIND_ROUTER && c.GetKind() != pb.ConnectionKind_CONNECTION_KIND_COMPANION {
			continue
		}
		n := &pb.SavedConnection{
			Id:          strings.TrimSpace(c.GetId()),
			Name:        strings.TrimSpace(c.GetName()),
			Kind:        c.GetKind(),
			Enabled:     c.GetEnabled(),
			Fingerprint: strings.ToLower(strings.TrimSpace(c.GetFingerprint())),
		}
		if n.Id == "" || ids[n.Id] {
			n.Id = newUUID()
		}
		ids[n.Id] = true
		switch n.Kind {
		case pb.ConnectionKind_CONNECTION_KIND_ROUTER:
			n.UseGateway = c.GetUseGateway()
			n.WifiNames = cleanWiFiNames(c.GetWifiNames())
			if base, _, ok := NormalizeAddress(c.GetRouterAddress()); ok {
				n.RouterAddress = base
			} else {
				n.RouterAddress = c.GetRouterAddress()
				invalid = append(invalid, n.Id)
			}
		case pb.ConnectionKind_CONNECTION_KIND_COMPANION:
			if address, _, _, _, ok := NormalizeCompanionAddress(c.GetCompanionAddress()); ok {
				n.CompanionAddress = address
			} else {
				n.CompanionAddress = c.GetCompanionAddress()
				invalid = append(invalid, n.Id)
			}
		}
		if n.Name != "" {
			names[strings.ToLower(n.Name)] = true
		}
		out.Connections = append(out.Connections, n)
	}
	// Default names after every typed one is known, so "Local Network 2" never repeats
	// a name the user gave.
	for _, n := range out.Connections {
		if n.Name != "" {
			continue
		}
		base := defaultRouterName
		if n.Kind == pb.ConnectionKind_CONNECTION_KIND_COMPANION {
			base = defaultCompanionName
		}
		name := base
		for i := 2; names[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s %d", base, i)
		}
		names[strings.ToLower(name)] = true
		n.Name = name
	}
	if id := s.GetSelectedId(); id != "" && ids[id] {
		out.SelectedId = id
	}
	return out, invalid
}

func cleanWiFiNames(names []string) []string {
	var out []string
	for _, name := range names {
		name = cleanWiFiName(name)
		if name == "" {
			continue
		}
		dup := false
		for _, kept := range out {
			if strings.EqualFold(kept, name) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, name)
		}
	}
	return out
}

// MigrateConnections builds the saved connections from the previous build's settings.
// The router entry always comes first, on unless the mode was "remote"; a companion
// entry follows when a remote address was set or the mode was "remote", on only then.
// Pins keep their legacy keys: the bare router host in router mode, host:port in
// remote mode.
func MigrateConnections(l *pb.LegacyConnectionSettings) *pb.ConnectionSettings {
	remote := l.GetConnectionMode() == "remote"
	pins := l.GetPins()

	routerAddress, routerHost, ok := NormalizeAddress(l.GetHostAddress())
	if !ok {
		routerAddress, routerHost, _ = NormalizeAddress(DefaultRouterAddress)
	}
	router := &pb.SavedConnection{
		Id:            l.GetRouterId(),
		Name:          defaultRouterName,
		Kind:          pb.ConnectionKind_CONNECTION_KIND_ROUTER,
		Enabled:       !remote,
		RouterAddress: routerAddress,
		WifiNames:     cleanWiFiNames(l.GetWifiWhitelist()),
		UseGateway:    l.GetUsesGateway(),
		Fingerprint:   strings.ToLower(pins[routerHost]),
	}
	out := &pb.ConnectionSettings{Version: ConnectionSettingsVersion, Connections: []*pb.SavedConnection{router}}

	text := strings.TrimSpace(l.GetRemoteAddress())
	if text != "" || remote {
		companion := &pb.SavedConnection{
			Id:               l.GetCompanionId(),
			Name:             defaultCompanionName,
			Kind:             pb.ConnectionKind_CONNECTION_KIND_COMPANION,
			Enabled:          remote,
			CompanionAddress: text,
		}
		if address, _, _, _, ok := NormalizeCompanionAddress(text); ok {
			companion.CompanionAddress = address
			companion.Fingerprint = strings.ToLower(pins[address])
			if companion.Fingerprint == "" && address != text {
				companion.Fingerprint = strings.ToLower(pins[text])
			}
		}
		out.Connections = append(out.Connections, companion)
	}
	return out
}

// newUUID is a random (version 4) UUID in its usual text form.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
