// Package mhs talks to the SCR01's admin web API, as its own web page does:
// /_get/mhs/public and parts of /_get/mhs need no sign-in; the rest needs the CSRF
// token from signing in with the admin password (/_set/mhs).
package mhs

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Client is one SCR01's session. Safe for concurrent use; requests go one at a time.
type Client struct {
	baseURL *url.URL
	origin  string
	http    *http.Client

	mu        sync.Mutex
	csrfToken string
	warmedUp  bool
}

// New makes a client for a base URL such as https://192.168.1.1. The SCR01's
// self-signed certificate is accepted only when the host is on the local network.
func New(baseURL string) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return nil, newError(pb.IssueKind_ISSUE_KIND_INVALID_ADDRESS, "")
	}
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			// The SCR01 serves a self-signed certificate, and it cannot be pinned (it
			// changes on a factory reset): trust it for a local host only.
			InsecureSkipVerify: model.IsLocalNetworkHost(parsed.Hostname()),
		},
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
	}
	return &Client{
		baseURL: parsed,
		origin:  parsed.Scheme + "://" + parsed.Host,
		http:    &http.Client{Transport: transport, Jar: jar, Timeout: 12 * time.Second},
	}, nil
}

// Close drops idle connections.
func (c *Client) Close() {
	c.http.CloseIdleConnections()
}

// Result is one poll.
type Result struct {
	// Always holds what the sign-in-free endpoints said; the signed-in details only
	// when Detailed.
	Status *pb.DeviceStatus
	// Why the signed-in details are missing, when they are.
	DetailError *Error
}

// CheckPassword signs in to the SCR01's web page with password, and out again. The
// companion uses it to check a client's admin password. A wrong password is an
// Error of kind WRONG_PASSWORD; anything else (the screen is on, no answer) means
// the page could not say.
func CheckPassword(ctx context.Context, baseURL, password string) error {
	c, err := New(baseURL)
	if err != nil {
		return err
	}
	defer c.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.warmUp(ctx); err != nil {
		return err
	}
	if err := c.signIn(ctx, password); err != nil {
		return err
	}
	_, _ = c.post(ctx, "/_set/mhs", object{"web:logout:b": true})
	return nil
}

// WrongPasswordError is what CheckPassword returns for a wrong password, for tests
// that stand in for the page.
func WrongPasswordError() error { return newError(pb.IssueKind_ISSUE_KIND_WRONG_PASSWORD, "") }

// IsWrongPassword reports whether CheckPassword said the password is wrong.
func IsWrongPassword(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == pb.IssueKind_ISSUE_KIND_WRONG_PASSWORD
}

// Identify asks the page at baseURL whether it is an SCR01: one request to its public
// endpoint (no sign-in, no password), on a client of its own. true when the reply
// carries the SCR01's sys: keys; false with a nil error when something else answered
// (another page, an error reply); an error when nothing answered.
func Identify(ctx context.Context, baseURL string) (bool, error) {
	c, err := New(baseURL)
	if err != nil {
		return false, err
	}
	defer c.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	payload, err := c.post(ctx, "/_get/mhs/public", publicBody)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		var mhsErr *Error
		if errors.As(err, &mhsErr) && mhsErr.Kind == pb.IssueKind_ISSUE_KIND_UNREACHABLE {
			return false, err
		}
		return false, nil
	}
	return hasPrefixedKey(payload, "sys:"), nil
}

// Fetch polls the SCR01. includeInfo also reads the parts that rarely change.
func (c *Client) Fetch(ctx context.Context, password string, includeInfo bool, now time.Time) (*Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.warmedUp {
		if err := c.warmUp(ctx); err != nil {
			return nil, err
		}
		c.warmedUp = true
	}

	r := newReading()

	// The public endpoint first, so a host that is not an SCR01 gets one request per
	// poll and not several.
	payload, err := c.post(ctx, "/_get/mhs/public", publicBody)
	if err != nil {
		var mhsErr *Error
		if errors.As(err, &mhsErr) && mhsErr.Kind == pb.IssueKind_ISSUE_KIND_UNREACHABLE {
			return nil, err
		}
		return nil, errNotSCR01
	}
	if !hasPrefixedKey(payload, "sys:") {
		return nil, errNotSCR01
	}
	r.merge(payload)

	if payload, err := c.post(ctx, "/_get/mhs", signInInfoBody); err == nil {
		r.merge(payload)
	}

	if detailErr := c.fetchDetail(ctx, r, password, includeInfo); detailErr != nil {
		return &Result{Status: r.finish(now), DetailError: detailErr}, nil
	}
	r.status.Detailed = true
	r.status.DetailsReadAt = ptr(now.Unix())
	return &Result{Status: r.finish(now)}, nil
}

func (c *Client) fetchDetail(ctx context.Context, r *reading, password string, includeInfo bool) *Error {
	for _, body := range []object{strengthBody, usageBody} {
		payload, err := c.signedIn(ctx, password, body)
		if err != nil {
			return AsError(err)
		}
		r.merge(payload)
	}
	bodies := []object{simBody, batteryBody, systemBody, devicesBody}
	if includeInfo {
		bodies = append(bodies, wifiBody, radioBody, roamingBody, modelNameBody)
	}
	for _, body := range bodies {
		payload, err := c.signedIn(ctx, password, body)
		if err != nil {
			if e := AsError(err); e.IsAccess() {
				return e
			}
			if ctx.Err() != nil {
				return AsError(ctx.Err())
			}
			// One the firmware refuses does not cost the rest.
			continue
		}
		// Only the keys asked for: some answers carry stale extras (the battery's
		// comes with radio:conn_status:i 0).
		r.merge(onlyKeys(payload, body))
	}
	return nil
}

// SignOut frees the SCR01's admin session for its web page.
func (c *Client) SignOut(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.csrfToken == "" {
		return
	}
	_, _ = c.post(ctx, "/_set/mhs", object{"web:logout:b": true})
	c.csrfToken = ""
}

func (c *Client) signedIn(ctx context.Context, password string, body object) (object, error) {
	payload, err := c.post(ctx, "/_get/mhs", body)
	var mhsErr *Error
	if !errors.As(err, &mhsErr) || !mhsErr.signedOut {
		return payload, err
	}
	if password == "" {
		return nil, newError(pb.IssueKind_ISSUE_KIND_PASSWORD_REQUIRED, "")
	}
	if err := c.signIn(ctx, password); err != nil {
		return nil, err
	}
	return c.post(ctx, "/_get/mhs", body)
}

func (c *Client) signIn(ctx context.Context, password string) error {
	c.csrfToken = ""
	payload, err := c.post(ctx, "/_set/mhs", object{"signin:password:s": password})
	if err != nil {
		if e := AsError(err); e.Kind == pb.IssueKind_ISSUE_KIND_OTHER || e.signedOut {
			return newError(pb.IssueKind_ISSUE_KIND_WRONG_PASSWORD, "")
		}
		return err
	}
	token := str(payload["csrf_token:s"])
	if token == "" {
		return newError(pb.IssueKind_ISSUE_KIND_WRONG_PASSWORD, "")
	}
	c.csrfToken = token
	return nil
}

func (c *Client) warmUp(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL.String(), nil)
	if err != nil {
		return newError(pb.IssueKind_ISSUE_KIND_INVALID_ADDRESS, "")
	}
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	response, err := c.http.Do(request)
	if err != nil {
		return transportError(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	return nil
}

func (c *Client) post(ctx context.Context, path string, body object) (object, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	target := c.baseURL.ResolveReference(&url.URL{Path: path})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(encoded))
	if err != nil {
		return nil, newError(pb.IssueKind_ISSUE_KIND_INVALID_ADDRESS, "")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Origin", c.origin)
	request.Header.Set("Referer", c.origin+"/")
	if c.csrfToken != "" {
		request.Header.Set("X-CSRF-TOKEN", c.csrfToken)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return nil, transportError(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, transportError(err)
	}

	var decoded object
	jsonErr := json.Unmarshal(data, &decoded)
	if jsonErr == nil {
		if code := str(decoded["code"]); code != "" {
			mhsErr := errorForCode(code, str(decoded["message"]))
			if mhsErr.signedOut || mhsErr.Kind == pb.IssueKind_ISSUE_KIND_PASSWORD_RESET {
				c.csrfToken = ""
			}
			return nil, mhsErr
		}
		// The web page treats a 200 with result: error as a failure.
		if str(decoded["result"]) == "error" {
			return nil, newError(pb.IssueKind_ISSUE_KIND_OTHER, str(decoded["message"]))
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, newError(pb.IssueKind_ISSUE_KIND_OTHER, response.Status)
	}
	if jsonErr != nil || decoded == nil {
		return nil, newError(pb.IssueKind_ISSUE_KIND_OTHER, "unreadable reply")
	}
	return decoded, nil
}

func transportError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return newError(pb.IssueKind_ISSUE_KIND_UNREACHABLE, transportReason(err))
}

// transportReason is a few words for the UI: not Go's `Post "https://…": dial tcp …`.
func transportReason(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "Timed out"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Connection refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "No route to the SCR01"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "Host not found"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return err.Error()
}

func hasPrefixedKey(payload object, prefix string) bool {
	for key := range payload {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func onlyKeys(payload, body object) object {
	filtered := object{}
	for key := range body {
		if value, ok := payload[key]; ok {
			filtered[key] = value
		}
	}
	return filtered
}

// MARK: Polls over time

// Combine turns one poll into what a client holds, given the status it held before:
// parts this poll did not read keep their last reading, and the device's own state
// (no SIM, no service) becomes the issue when nothing else is wrong.
func Combine(result *Result, previous *pb.DeviceStatus, includedInfo bool) (*pb.DeviceStatus, *pb.Issue) {
	status := result.Status
	if !status.Detailed {
		if previous != nil && previous.Detailed {
			status = withBasics(previous, status)
		}
		return status, result.DetailError.Issue()
	}
	if previous != nil {
		if !includedInfo {
			keepInfo(status, previous)
		}
		// Right after a sign-in the SCR01 can answer without data_usage:o: keep the
		// last reading rather than blanking the meters.
		if !status.GetMonthlyUsage().GetAvailable() && previous.GetMonthlyUsage().GetAvailable() {
			status.MonthlyUsage = previous.MonthlyUsage
		}
		if !status.GetThreeDayUsage().GetAvailable() && previous.GetThreeDayUsage().GetAvailable() {
			status.ThreeDayUsage = previous.ThreeDayUsage
		}
	}
	return status, StateIssue(status)
}

// The previous status, with whatever this poll read without a sign-in on top: the
// page's own data always, and the signal, usage and the rest when the device gave
// them before it asked for the password. What it did not read stays as last read.
func withBasics(previous, basic *pb.DeviceStatus) *pb.DeviceStatus {
	next := proto.Clone(previous).(*pb.DeviceStatus)
	next.SignalCurrent = basic.SignalCurrent
	if basic.SignalPercent != nil {
		next.SignalPercent = basic.SignalPercent
		if basic.RadioTechnology != pb.RadioTechnology_RADIO_TECHNOLOGY_UNSPECIFIED {
			next.RadioTechnology = basic.RadioTechnology
		}
		next.SignalBars = model.Bars(next.SignalPercent, -1, next.RadioConnected)
		next.SignalFraction = model.SignalFraction(next.SignalPercent, next.SignalBars)
	}
	if basic.GetMonthlyUsage().GetAvailable() {
		next.MonthlyUsage = basic.MonthlyUsage
	}
	if basic.GetThreeDayUsage().GetAvailable() {
		next.ThreeDayUsage = basic.ThreeDayUsage
	}
	if basic.RadioStatusKnown {
		next.RadioStatusKnown = true
		next.RadioConnected = basic.RadioConnected
	}
	if basic.SimAvailable != nil {
		next.SimAvailable = basic.SimAvailable
	}
	if basic.BatteryPercent != nil {
		next.BatteryPercent = basic.BatteryPercent
	}
	if basic.UptimeSeconds != nil {
		next.UptimeSeconds = basic.UptimeSeconds
	}
	if basic.ConnectedCount != nil {
		next.ConnectedCount = basic.ConnectedCount
		next.MaxDevices = basic.MaxDevices
		next.Devices = basic.Devices
	}
	if basic.Carrier != "" {
		next.Carrier = basic.Carrier
	}
	if basic.DeviceName != "" {
		next.DeviceName = basic.DeviceName
	}
	if basic.SystemType != "" {
		next.SystemType = basic.SystemType
	}
	if next.SoftwareVersion == "" {
		next.SoftwareVersion = basic.SoftwareVersion
	}
	if basic.CommunicationMode != pb.CommunicationMode_COMMUNICATION_MODE_UNSPECIFIED {
		next.CommunicationMode = basic.CommunicationMode
	}
	next.CommunicationModeLocked = basic.CommunicationModeLocked
	return next
}

// The parts read only every few polls.
func keepInfo(status, old *pb.DeviceStatus) {
	keep := func(target *string, value string) {
		if *target == "" {
			*target = value
		}
	}
	keep(&status.Model, old.Model)
	keep(&status.ModelName, old.ModelName)
	keep(&status.SerialNumber, old.SerialNumber)
	keep(&status.SoftwareVersion, old.SoftwareVersion)
	keep(&status.LanIpv4, old.LanIpv4)
	keep(&status.LanIpv6, old.LanIpv6)
	keep(&status.MacAddress, old.MacAddress)
	keep(&status.WanAddress, old.WanAddress)
	keep(&status.Imei, old.Imei)
	keep(&status.PhoneNumber, old.PhoneNumber)
	keep(&status.RoamingCarrier, old.RoamingCarrier)
	if status.RoamingEnabled == nil {
		status.RoamingEnabled = old.RoamingEnabled
	}
	if status.Wifi == nil {
		status.Wifi = old.Wifi
	}
}

// StateIssue is the device's own state as the issue: no SIM, no service.
func StateIssue(status *pb.DeviceStatus) *pb.Issue {
	if status.SimAvailable != nil && !*status.SimAvailable {
		return &pb.Issue{Kind: pb.IssueKind_ISSUE_KIND_NO_SIM}
	}
	if status.RadioStatusKnown && !status.RadioConnected {
		return &pb.Issue{Kind: pb.IssueKind_ISSUE_KIND_NO_SERVICE}
	}
	return nil
}
