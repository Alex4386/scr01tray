// Package android reads what Android on the SCR01 reports beyond its web API:
// radio metrics, battery, SIM and text messages. It parses the output of shell
// commands, so the same code serves the companion (running them on the device)
// and a Mac client (running them over ADB).
package android

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// The commands whose output the parsers read.
const (
	BatteryCommand   = "dumpsys battery"
	RegistryCommand  = "dumpsys telephony.registry | grep -E 'Phone Id=|mSignalStrength=|mServiceState=|mTelephonyDisplayInfo'"
	PropsCommand     = "getprop gsm.sim.state; getprop gsm.operator.alpha"
	MessagesCommand  = "content query --uri content://sms/inbox --projection _id:address:date:read:body --sort 'date DESC'"
	ScreenOffCommand = "input keyevent 223"
)

// Status parses the three status commands' output.
func Status(battery, registry, props string) *pb.AndroidStatus {
	status := &pb.AndroidStatus{}
	if strings.TrimSpace(battery) != "" {
		status.Battery = Battery(battery)
	}
	if strings.TrimSpace(registry) != "" {
		status.Radio = Radio(registry)
	}
	if strings.TrimSpace(props) != "" {
		status.Telephony = Props(props)
	}
	return status
}

// DeniedError is Android refusing the SMS provider: the shell user lacks READ_SMS.
type DeniedError struct{ Line string }

func (e *DeniedError) Error() string { return "SMS provider refused: " + e.Line }

// Messages parses `content query` rows. A body can hold commas and line breaks, so
// it is asked for last and runs to the next row.
func Messages(text string) ([]*pb.SmsMessage, error) {
	if strings.Contains(text, "Permission Denial") || strings.Contains(text, "SecurityException") ||
		strings.Contains(text, "Error while accessing provider") {
		line, _, _ := strings.Cut(text, "\n")
		return nil, &DeniedError{Line: strings.TrimSpace(line)}
	}

	var rows []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "Row: ") {
			rows = append(rows, line)
		} else if len(rows) > 0 {
			rows[len(rows)-1] += "\n" + line
		}
	}

	messages := make([]*pb.SmsMessage, 0, len(rows))
	for _, row := range rows {
		if message := messageRow(row); message != nil {
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func messageRow(row string) *pb.SmsMessage {
	rest, ok := after(row, "_id=")
	if !ok {
		return nil
	}
	id, rest, ok := strings.Cut(rest, ", address=")
	if !ok {
		return nil
	}
	address, rest, ok := strings.Cut(rest, ", date=")
	if !ok {
		return nil
	}
	date, rest, ok := strings.Cut(rest, ", read=")
	if !ok {
		return nil
	}
	read, body, ok := strings.Cut(rest, ", body=")
	if !ok {
		return nil
	}
	idValue, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil
	}
	dateValue, err := strconv.ParseInt(date, 10, 64)
	if err != nil {
		return nil
	}
	body = strings.TrimRight(body, "\r\n")
	return &pb.SmsMessage{
		Id:      idValue,
		Address: nullable(address),
		DateMs:  dateValue,
		Body:    nullable(body),
		Read:    read == "1",
	}
}

// Radio parses RegistryCommand's output. The dump has a section per SIM slot (each
// after a "Phone Id=" line): the one with data in service is read, or else the first.
func Radio(text string) *pb.RadioMetrics {
	return radioSection(phoneSection(text))
}

// phoneSection picks the slot that carries data: its mServiceState has
// mDataRegState=0. Without slots (one SIM, or older output), all of it.
func phoneSection(text string) string {
	var sections []string
	var current []string
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "Phone Id=") && len(current) > 0 {
			sections = append(sections, strings.Join(current, "\n"))
			current = nil
		}
		current = append(current, line)
	}
	sections = append(sections, strings.Join(current, "\n"))
	for _, section := range sections {
		if line, ok := lineWith(strings.Split(section, "\n"), "mServiceState="); ok && word(line, "mDataRegState=") == "0" {
			return section
		}
	}
	for _, section := range sections {
		if strings.Contains(section, "mServiceState=") || strings.Contains(section, "mSignalStrength=") {
			return section
		}
	}
	return text
}

// nrStates, best first: a service state lists one per registration (voice, data,
// Wi‑Fi), the voice one first and NONE, so the best of them is the data's.
var nrStates = []string{"CONNECTED", "NOT_RESTRICTED", "RESTRICTED", "NONE"}

func radioSection(text string) *pb.RadioMetrics {
	metrics := &pb.RadioMetrics{}
	lines := strings.Split(text, "\n")

	if line, ok := lineWith(lines, "mSignalStrength="); ok {
		if lte, ok := segment(line, "mLte=", "mNr=", "primary="); ok {
			cell := &pb.CellMetrics{
				Rsrp: intValue(lte, "rsrp"), Rsrq: intValue(lte, "rsrq"), Sinr: intValue(lte, "rssnr"),
				Rssi: intValue(lte, "rssi"), Level: intValue(lte, "level"),
			}
			if !emptyCell(cell) {
				metrics.Lte = cell
			}
		}
		if nr, ok := segment(line, "mNr=", "primary="); ok {
			cell := &pb.CellMetrics{
				Rsrp: intValue(nr, "ssRsrp"), Rsrq: intValue(nr, "ssRsrq"), Sinr: intValue(nr, "ssSinr"),
				Level: intValue(nr, "level"),
			}
			if !emptyCell(cell) {
				metrics.Nr = cell
			}
		}
	}

	standalone := false
	if line, ok := lineWith(lines, "mServiceState="); ok {
		metrics.NrState = bestNrState(line)
		if rest, ok := after(line, "getRilDataRadioTechnology="); ok {
			if _, inner, ok := strings.Cut(rest, "("); ok {
				if name, _, ok := strings.Cut(inner, ")"); ok {
					metrics.DataTechnology = name
				}
			}
		}
		// The data registration (PS over the mobile network) on NR is 5G SA.
		if data, ok := dataRegistration(line); ok {
			if tech := word(data, "accessNetworkTechnology="); tech != "" {
				if tech == "NR" {
					standalone = true
				}
				if metrics.DataTechnology == "" {
					metrics.DataTechnology = tech
				}
			}
		}
		if value := word(line, "mDataRegState="); value != "" {
			metrics.InService = ptr(value == "0")
		}
		if value := word(line, "isUsingCarrierAggregation=", "mIsUsingCarrierAggregation="); value != "" {
			metrics.CarrierAggregation = ptr(value == "true")
		}
		if value := word(line, "mChannelNumber="); value != "" {
			if number, err := strconv.Atoi(value); err == nil && number >= 0 && number != math.MaxInt32 {
				metrics.ChannelNumber = ptr(int32(number))
			}
		}
		if rest, ok := after(line, "mCellBandwidths=["); ok {
			list, _, _ := strings.Cut(rest, "]")
			for _, item := range strings.Split(list, ",") {
				if khz, err := strconv.ParseFloat(strings.TrimSpace(item), 64); err == nil && khz > 0 {
					metrics.BandwidthsMhz = append(metrics.BandwidthsMhz, khz/1000)
				}
			}
		}
	}
	if line, ok := lineWith(lines, "mTelephonyDisplayInfo"); ok {
		metrics.DisplayNetwork = word(line, "network=")
		metrics.DisplayOverride = word(line, "override=")
	}

	switch {
	case metrics.DataTechnology == "NR", metrics.DataTechnology == "NR_SA", standalone, metrics.NrState == "CONNECTED":
		metrics.FiveG = true
	case strings.HasPrefix(metrics.DisplayOverride, "NR_"), metrics.DisplayNetwork == "NR":
		metrics.FiveG = true
	}
	metrics.Access = radioAccess(metrics, standalone)
	best := int32(-1)
	for _, cell := range []*pb.CellMetrics{metrics.Nr, metrics.Lte} {
		if cell != nil && cell.Level != nil && *cell.Level > best {
			best = *cell.Level
		}
	}
	if best >= 0 {
		metrics.Percent = ptr(min(best, 4) * 25)
	}
	return metrics
}

// radioAccess is what the radio is on now, from what radioSection read.
func radioAccess(m *pb.RadioMetrics, standalone bool) pb.RadioAccess {
	tech := m.DataTechnology
	switch {
	case m.InService != nil && !*m.InService:
		return pb.RadioAccess_RADIO_ACCESS_NONE
	case tech == "NR", tech == "NR_SA", standalone:
		return pb.RadioAccess_RADIO_ACCESS_NR_SA
	case m.NrState == "CONNECTED", strings.HasPrefix(m.DisplayOverride, "NR_NSA"):
		return pb.RadioAccess_RADIO_ACCESS_NR_NSA
	case tech == "LTE_CA", m.GetCarrierAggregation():
		return pb.RadioAccess_RADIO_ACCESS_LTE_CA
	case tech == "LTE":
		return pb.RadioAccess_RADIO_ACCESS_LTE
	case tech == "" && m.InService == nil:
		return pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED
	}
	return pb.RadioAccess_RADIO_ACCESS_OTHER
}

// bestNrState: the best nrState in the service state (see nrStates).
func bestNrState(line string) string {
	found := map[string]bool{}
	rest := line
	for {
		i := strings.Index(rest, "nrState=")
		if i < 0 {
			break
		}
		rest = rest[i:]
		if state := word(rest, "nrState="); state != "" {
			found[state] = true
		}
		rest = rest[len("nrState="):]
	}
	for _, state := range nrStates {
		if found[state] {
			return state
		}
	}
	return ""
}

// dataRegistration: the NetworkRegistrationInfo for data over the mobile network.
func dataRegistration(line string) (string, bool) {
	for _, part := range strings.Split(line, "NetworkRegistrationInfo{")[1:] {
		part, _, _ = strings.Cut(part, "}")
		if strings.Contains(part, "domain=PS") && strings.Contains(part, "transportType=WWAN") {
			return part, true
		}
	}
	return "", false
}

// Props parses two getprop lines: gsm.sim.state, then gsm.operator.alpha.
func Props(text string) *pb.Telephony {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	telephony := &pb.Telephony{}
	if len(lines) > 0 {
		telephony.SimState = lines[0]
		telephony.SimReady = simReady(lines[0])
	}
	if len(lines) > 1 {
		name, _, _ := strings.Cut(lines[1], ",")
		telephony.OperatorName = name
	}
	return telephony
}

func simReady(state string) *bool {
	absent := true
	for _, slot := range strings.Split(state, ",") {
		switch strings.TrimSpace(slot) {
		case "READY", "LOADED":
			return ptr(true)
		case "ABSENT", "NOT_READY", "":
		default:
			absent = false
		}
	}
	if absent {
		return ptr(false)
	}
	return nil
}

// Battery parses `dumpsys battery`.
func Battery(text string) *pb.Battery {
	fields := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if key, value, ok := strings.Cut(line, ":"); ok {
			fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	battery := &pb.Battery{}
	if level, err := strconv.Atoi(fields["level"]); err == nil {
		battery.Level = ptr(int32(level))
	}
	if tenths, err := strconv.ParseFloat(fields["temperature"], 64); err == nil {
		battery.TemperatureC = ptr(tenths / 10)
	}
	switch fields["status"] {
	case "2":
		battery.Charge = pb.Battery_CHARGE_CHARGING
	case "3":
		battery.Charge = pb.Battery_CHARGE_DISCHARGING
	case "4":
		battery.Charge = pb.Battery_CHARGE_NOT_CHARGING
	case "5":
		battery.Charge = pb.Battery_CHARGE_FULL
	}
	switch {
	case fields["AC powered"] == "true":
		battery.PowerSource = "AC"
	case fields["USB powered"] == "true":
		battery.PowerSource = "USB"
	case fields["Wireless powered"] == "true":
		battery.PowerSource = "Wireless"
	}
	return battery
}

// Devices parses `adb devices -l`, for a client that runs adb.
func Devices(text string) []*pb.AdbDevice {
	var devices []*pb.AdbDevice
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		device := &pb.AdbDevice{Serial: parts[0], StateText: parts[1]}
		switch parts[1] {
		case "device":
			device.State = pb.AdbDevice_STATE_DEVICE
		case "unauthorized":
			device.State = pb.AdbDevice_STATE_UNAUTHORIZED
		case "offline":
			device.State = pb.AdbDevice_STATE_OFFLINE
		}
		for _, part := range parts[2:] {
			if key, value, ok := strings.Cut(part, ":"); ok {
				switch key {
				case "model":
					device.Model = value
				case "product":
					device.Product = value
				}
			}
		}
		device.Wireless = strings.Contains(device.Serial, ":")
		name := strings.ToUpper(device.Model + " " + device.Product)
		device.Scr01 = strings.Contains(name, "H412") || strings.Contains(name, "SCR01")
		devices = append(devices, device)
	}
	return devices
}

// IsDenied reports whether err is Android refusing the SMS provider.
func IsDenied(err error) (string, bool) {
	var denied *DeniedError
	if errors.As(err, &denied) {
		return denied.Line, true
	}
	return "", false
}

// MARK: helpers

// Go's regexp has no lookbehind: a key must start the text or follow a non-letter.
var intPatterns = func() map[string]*regexp.Regexp {
	patterns := map[string]*regexp.Regexp{}
	for _, key := range []string{"rsrp", "rsrq", "rssnr", "rssi", "level", "ssRsrp", "ssRsrq", "ssSinr"} {
		patterns[key] = regexp.MustCompile(`(?:^|[^A-Za-z])` + key + `\s*=\s*(-?\d+)`)
	}
	return patterns
}()

// intValue reads key=N. Android's "no value" is Int32 max (or min).
func intValue(text, key string) *int32 {
	match := intPatterns[key].FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	value, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || value >= math.MaxInt32 || value <= math.MinInt32 {
		return nil
	}
	return ptr(int32(value))
}

func emptyCell(cell *pb.CellMetrics) bool {
	return cell.Rsrp == nil && cell.Rsrq == nil && cell.Sinr == nil && cell.Rssi == nil
}

func segment(line, start string, ends ...string) (string, bool) {
	rest, ok := after(line, start)
	if !ok {
		return "", false
	}
	end := len(rest)
	for _, marker := range ends {
		if i := strings.Index(rest, marker); i >= 0 && i < end {
			end = i
		}
	}
	return rest[:end], true
}

func word(line string, keys ...string) string {
	for _, key := range keys {
		rest, ok := after(line, key)
		if !ok {
			continue
		}
		end := strings.IndexFunc(rest, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ',' || r == '}' || r == ')' || r == '\n'
		})
		if end >= 0 {
			rest = rest[:end]
		}
		rest, _, _ = strings.Cut(rest, "(")
		if rest != "" {
			return rest
		}
	}
	return ""
}

func after(text, marker string) (string, bool) {
	i := strings.Index(text, marker)
	if i < 0 {
		return "", false
	}
	return text[i+len(marker):], true
}

func lineWith(lines []string, marker string) (string, bool) {
	for _, line := range lines {
		if strings.Contains(line, marker) {
			return line, true
		}
	}
	return "", false
}

func nullable(text string) string {
	if text == "NULL" {
		return ""
	}
	return text
}

func ptr[T any](value T) *T { return &value }

// PreciseCallCommand reads the precise call state lines of `dumpsys telephony.registry`
// (the app holds DUMP; no root). The incoming number line is never printed.
const PreciseCallCommand = "dumpsys telephony.registry | grep -E 'mForegroundCallState=|mRingingCallState=|mPreciseCallState=|mCallDisconnectCause=|mCallPreciseDisconnectCause='"

// PreciseCall is Android's precise call state (PreciseCallState values) and the last
// disconnect causes; -1 when not given.
type PreciseCall struct {
	Foreground   int
	Ringing      int
	Cause        int
	PreciseCause int
	// Known: a foreground state was printed at all.
	Known bool
}

// ParsePreciseCallState reads PreciseCallCommand's output. With several phones the
// first one whose foreground call is not idle wins.
func ParsePreciseCallState(text string) PreciseCall {
	var phones []PreciseCall
	current := func() *PreciseCall {
		if len(phones) == 0 {
			phones = append(phones, PreciseCall{Foreground: -1, Ringing: -1, Cause: -1, PreciseCause: -1})
		}
		return &phones[len(phones)-1]
	}
	number := func(s string) (int, bool) {
		s = strings.TrimSpace(s)
		end := 0
		for end < len(s) && (s[end] == '-' || (s[end] >= '0' && s[end] <= '9')) {
			end++
		}
		n, err := strconv.Atoi(s[:end])
		return n, err == nil
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "mForegroundCallState="):
			if len(phones) > 0 && phones[len(phones)-1].Known {
				phones = append(phones, PreciseCall{Foreground: -1, Ringing: -1, Cause: -1, PreciseCause: -1})
			}
			if n, ok := number(strings.TrimPrefix(line, "mForegroundCallState=")); ok {
				p := current()
				p.Foreground, p.Known = n, true
			}
		case strings.HasPrefix(line, "mRingingCallState="):
			if n, ok := number(strings.TrimPrefix(line, "mRingingCallState=")); ok {
				current().Ringing = n
			}
		case strings.HasPrefix(line, "mPreciseCallState="):
			p := current()
			rest := strings.TrimPrefix(line, "mPreciseCallState=")
			for _, part := range strings.Split(rest, ",") {
				name, value, ok := strings.Cut(part, ":")
				if !ok {
					continue
				}
				n, ok := number(value)
				if !ok {
					continue
				}
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "foreground call state":
					if !p.Known {
						p.Foreground, p.Known = n, true
					}
				case "ringing call state":
					if p.Ringing < 0 {
						p.Ringing = n
					}
				case "disconnect cause":
					if p.Cause < 0 {
						p.Cause = n
					}
				case "precise disconnect cause":
					if p.PreciseCause < 0 {
						p.PreciseCause = n
					}
				}
			}
		case strings.HasPrefix(line, "mCallDisconnectCause="):
			if n, ok := number(strings.TrimPrefix(line, "mCallDisconnectCause=")); ok {
				current().Cause = n
			}
		case strings.HasPrefix(line, "mCallPreciseDisconnectCause="):
			if n, ok := number(strings.TrimPrefix(line, "mCallPreciseDisconnectCause=")); ok {
				current().PreciseCause = n
			}
		}
	}
	for _, p := range phones {
		if p.Known && p.Foreground > 0 {
			return p
		}
	}
	if len(phones) > 0 {
		return phones[0]
	}
	return PreciseCall{Foreground: -1, Ringing: -1, Cause: -1, PreciseCause: -1}
}
