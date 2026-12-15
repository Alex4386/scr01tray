package android

import (
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Lines as Android 11 prints them.
const registry = `  mSignalStrength=SignalStrength:{mCdma=CellSignalStrengthCdma: cdmaDbm=2147483647 mGsm=CellSignalStrengthGsm: rssi=2147483647 mLte=CellSignalStrengthLte: rssi=-57 rsrp=-87 rsrq=-11 rssnr=22 cqi=2147483647 ta=2147483647 level=4 parametersUseForLevel=0 mNr=CellSignalStrengthNr:{ csiRsrp = 2147483647 csiRsrq = 2147483647 csiSinr = 2147483647 ssRsrp = -91 ssRsrq = -12 ssSinr = 15 level = 3 } primary=CellSignalStrengthLte}
  mServiceState={mVoiceRegState=0(IN_SERVICE), mDataRegState=0(IN_SERVICE), mChannelNumber=1350, mCellBandwidths=[20000, 10000], mOperatorAlphaLong=LG U+, getRilDataRadioTechnology=14(LTE), isUsingCarrierAggregation=true, nrState=CONNECTED, mNrFrequencyRange=0}`

func TestRadio(t *testing.T) {
	r := Radio(registry)
	if r.Nr == nil || r.Nr.GetRsrp() != -91 || r.Nr.GetRsrq() != -12 || r.Nr.GetSinr() != 15 || r.Nr.GetLevel() != 3 {
		t.Errorf("nr: %v", r.Nr)
	}
	if r.Lte == nil || r.Lte.GetRsrp() != -87 || r.Lte.GetRsrq() != -11 || r.Lte.GetSinr() != 22 || r.Lte.GetRssi() != -57 {
		t.Errorf("lte: %v", r.Lte)
	}
	if !r.GetCarrierAggregation() || len(r.BandwidthsMhz) != 2 || r.BandwidthsMhz[0] != 20 || r.GetChannelNumber() != 1350 {
		t.Errorf("ca %v bw %v ch %v", r.GetCarrierAggregation(), r.BandwidthsMhz, r.GetChannelNumber())
	}
	if !r.FiveG || r.DataTechnology != "LTE" || !r.GetInService() || r.GetPercent() != 100 {
		t.Errorf("5g %v tech %q service %v percent %d", r.FiveG, r.DataTechnology, r.GetInService(), r.GetPercent())
	}
}

// Two slots, the first without a SIM; in the second, the voice registration's
// nrState (NONE) comes before the data one's, and the status bar says 5G NSA.
const twoSlots = `Phone Id=0
  mServiceState={mVoiceRegState=1(OUT_OF_SERVICE), mDataRegState=1(OUT_OF_SERVICE), nrState=NONE}
  mSignalStrength=SignalStrength:{mLte=CellSignalStrengthLte: rssi=2147483647 rsrp=2147483647 rsrq=2147483647 rssnr=2147483647 level=0 mNr=CellSignalStrengthNr:{ ssRsrp = 2147483647 level = 0 } primary=CellSignalStrengthLte}
  mTelephonyDisplayInfo=TelephonyDisplayInfo {network=UNKNOWN, override=NONE}
Phone Id=1
  mServiceState={mVoiceRegState=0(IN_SERVICE), mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=14(LTE), mNetworkRegistrationInfos=[NetworkRegistrationInfo{ domain=CS transportType=WWAN registrationState=HOME accessNetworkTechnology=LTE nrState=NONE}, NetworkRegistrationInfo{ domain=PS transportType=WWAN registrationState=HOME accessNetworkTechnology=LTE nrState=CONNECTED}]}
  mSignalStrength=SignalStrength:{mLte=CellSignalStrengthLte: rssi=-60 rsrp=-95 rsrq=-10 rssnr=12 level=3 mNr=CellSignalStrengthNr:{ ssRsrp = -98 ssRsrq = -11 ssSinr = 9 level = 3 } primary=CellSignalStrengthLte}
  mTelephonyDisplayInfo=TelephonyDisplayInfo {network=LTE, override=NR_NSA}`

func TestRadioPicksTheSlotWithDataAndSeesNSA(t *testing.T) {
	r := Radio(twoSlots)
	if !r.FiveG || r.NrState != "CONNECTED" || r.DisplayOverride != "NR_NSA" || r.DisplayNetwork != "LTE" {
		t.Errorf("5g %v nr %q display %q/%q", r.FiveG, r.NrState, r.DisplayNetwork, r.DisplayOverride)
	}
	if !r.GetInService() || r.Lte.GetRsrp() != -95 || r.GetPercent() != 75 {
		t.Errorf("service %v rsrp %v percent %d", r.GetInService(), r.Lte.GetRsrp(), r.GetPercent())
	}
}

func TestRadioOnLTEAlone(t *testing.T) {
	text := `  mServiceState={mVoiceRegState=0(IN_SERVICE), mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=14(LTE), mNetworkRegistrationInfos=[NetworkRegistrationInfo{ domain=PS transportType=WWAN accessNetworkTechnology=LTE nrState=NONE}]}
  mTelephonyDisplayInfo=TelephonyDisplayInfo {network=LTE, override=LTE_CA}`
	if r := Radio(text); r.FiveG || r.DataTechnology != "LTE" {
		t.Errorf("5g %v tech %q", r.FiveG, r.DataTechnology)
	}
}

func TestRadioStandalone(t *testing.T) {
	text := `  mServiceState={mDataRegState=0(IN_SERVICE), mNetworkRegistrationInfos=[NetworkRegistrationInfo{ domain=PS transportType=WWAN accessNetworkTechnology=NR nrState=NONE}]}`
	if r := Radio(text); !r.FiveG || r.DataTechnology != "NR" {
		t.Errorf("5g %v tech %q", r.FiveG, r.DataTechnology)
	}
}

func TestRadioAccess(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       pb.RadioAccess
	}{
		{"SA", `  mServiceState={mVoiceRegState=0(IN_SERVICE), mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=20(NR_SA), nrState=NONE}`, pb.RadioAccess_RADIO_ACCESS_NR_SA},
		{"NSA", `  mServiceState={mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=14(LTE), nrState=CONNECTED}`, pb.RadioAccess_RADIO_ACCESS_NR_NSA},
		{"NSA display", twoSlots, pb.RadioAccess_RADIO_ACCESS_NR_NSA},
		{"CA", `  mServiceState={mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=19(LTE_CA), nrState=NONE}`, pb.RadioAccess_RADIO_ACCESS_LTE_CA},
		{"CA flag", `  mServiceState={mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=14(LTE), isUsingCarrierAggregation=true, nrState=NONE}`, pb.RadioAccess_RADIO_ACCESS_LTE_CA},
		{"LTE", `  mServiceState={mDataRegState=0(IN_SERVICE), getRilDataRadioTechnology=14(LTE), nrState=NONE}`, pb.RadioAccess_RADIO_ACCESS_LTE},
		{"none", `  mServiceState={mDataRegState=1(OUT_OF_SERVICE), getRilDataRadioTechnology=0(Unknown), nrState=NONE}`, pb.RadioAccess_RADIO_ACCESS_NONE},
		{"nothing", ``, pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED},
	} {
		r := Radio(c.text)
		if r.Access != c.want {
			t.Errorf("%s: %v, want %v", c.name, r.Access, c.want)
		}
		if c.want == pb.RadioAccess_RADIO_ACCESS_NR_SA && !r.FiveG {
			t.Errorf("%s: not 5G", c.name)
		}
	}
}

func TestMessages(t *testing.T) {
	text := "Row: 0 _id=12, address=+821012345678, date=1765500000000, read=0, body=Hello, world\nsecond line\n" +
		"Row: 1 _id=11, address=NULL, date=1765400000000, read=1, body=NULL\n"
	messages, err := Messages(text)
	if err != nil || len(messages) != 2 {
		t.Fatalf("%v %d", err, len(messages))
	}
	if m := messages[0]; m.Id != 12 || m.Body != "Hello, world\nsecond line" || m.Read || m.DateMs != 1765500000000 {
		t.Errorf("first: %v", m)
	}
	if m := messages[1]; m.Address != "" || m.Body != "" || !m.Read {
		t.Errorf("second: %v", m)
	}
	if messages, err := Messages("No result found.\n"); err != nil || len(messages) != 0 {
		t.Errorf("empty: %v %d", err, len(messages))
	}
	_, err = Messages("Error while accessing provider:sms\njava.lang.SecurityException: Permission Denial")
	if line, ok := IsDenied(err); !ok || line != "Error while accessing provider:sms" {
		t.Errorf("denied: %v", err)
	}
}

func TestBattery(t *testing.T) {
	b := Battery("Current Battery Service state:\n  AC powered: false\n  USB powered: true\n  status: 2\n  level: 85\n  temperature: 312\n")
	if b.GetLevel() != 85 || b.GetTemperatureC() != 31.2 || b.Charge != pb.Battery_CHARGE_CHARGING || b.PowerSource != "USB" {
		t.Errorf("%v", b)
	}
}

func TestProps(t *testing.T) {
	if p := Props("READY\nLG U+,\n"); !p.GetSimReady() || p.OperatorName != "LG U+" {
		t.Errorf("%v", p)
	}
	if p := Props("ABSENT\n\n"); p.SimReady == nil || *p.SimReady {
		t.Errorf("absent: %v", p)
	}
	if p := Props("PIN_REQUIRED\n"); p.SimReady != nil {
		t.Errorf("pin: %v", p)
	}
}

func TestDevices(t *testing.T) {
	devices := Devices("List of devices attached\nR5CT1234 device usb:1-1 product:SCR01_jp_kdi model:SM_H412J device:scr01\n192.168.1.1:5555 unauthorized\n")
	if len(devices) != 2 || !devices[0].Scr01 || devices[0].Wireless || devices[1].State != pb.AdbDevice_STATE_UNAUTHORIZED || !devices[1].Wireless {
		t.Errorf("%v", devices)
	}
}

func TestParsePreciseCallState(t *testing.T) {
	text := `  mRingingCallState=0
  mForegroundCallState=4
  mPreciseCallState=Ringing call state: 0, Foreground call state: 4, Background call state: 0, Disconnect cause: -1, Precise disconnect cause: -1
  mCallDisconnectCause=-1
  mCallPreciseDisconnectCause=-1
  mRingingCallState=0
  mForegroundCallState=0
  mCallDisconnectCause=4
`
	p := ParsePreciseCallState(text)
	if !p.Known || p.Foreground != 4 || p.Cause != -1 || p.Ringing != 0 {
		t.Fatalf("%+v", p)
	}
	ended := ParsePreciseCallState("mPreciseCallState=Ringing call state: 0, Foreground call state: 7, Background call state: 0, Disconnect cause: 4, Precise disconnect cause: 17\n")
	if !ended.Known || ended.Foreground != 7 || ended.Cause != 4 || ended.PreciseCause != 17 {
		t.Fatalf("%+v", ended)
	}
	if none := ParsePreciseCallState("mCallState=0\n"); none.Known {
		t.Fatalf("%+v", none)
	}
}
