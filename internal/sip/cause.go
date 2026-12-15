package sip

// Android's call states for SIP: PreciseCallState values (android.telephony.PreciseCallState).
const (
	PreciseIdle          = 0
	PreciseActive        = 1
	PreciseHolding       = 2
	PreciseDialing       = 3
	PreciseAlerting      = 4
	PreciseIncoming      = 5
	PreciseWaiting       = 6
	PreciseDisconnected  = 7
	PreciseDisconnecting = 8
)

// preciseCauses maps PreciseDisconnectCause (3GPP TS 24.008 cause values, as Android
// 11's PreciseDisconnectCause.java numbers them) to SIP.
var preciseCauses = map[int]int{
	1:  404, // UNOBTAINABLE_NUMBER
	3:  404, // NO_ROUTE_TO_DESTINATION
	17: 486, // USER_BUSY
	18: 480, // NO_USER_RESPONDING
	19: 480, // USER_ALERTING_NO_ANSWER
	21: 603, // CALL_REJECTED
	22: 404, // NUMBER_CHANGED
	27: 480, // DESTINATION_OUT_OF_ORDER
	28: 484, // INVALID_NUMBER_FORMAT
	34: 503, // NO_CIRCUIT_AVAIL
	38: 503, // NETWORK_OUT_OF_ORDER
	41: 503, // TEMPORARY_FAILURE
	42: 503, // SWITCHING_CONGESTION
	44: 503, // CHANNEL_NOT_AVAIL
	47: 503, // RESOURCES_UNAVAILABLE_UNSPECIFIED
}

// disconnectCauses maps android.telephony.DisconnectCause (Android 11) to SIP.
var disconnectCauses = map[int]int{
	4:  486, // BUSY
	5:  503, // CONGESTION
	7:  404, // INVALID_NUMBER
	8:  404, // NUMBER_UNREACHABLE
	9:  503, // SERVER_UNREACHABLE
	13: 480, // TIMED_OUT
	14: 503, // LOST_SIGNAL
	16: 603, // INCOMING_REJECTED
	18: 503, // OUT_OF_SERVICE
}

// StatusForCause is the SIP final response for an outgoing call Android ended before
// it was answered: the precise (3GPP) cause first, then DisconnectCause, else 480.
// -1 or 0 mean unknown.
func StatusForCause(precise, cause int) int {
	if code, ok := preciseCauses[precise]; ok {
		return code
	}
	if code, ok := disconnectCauses[cause]; ok {
		return code
	}
	return 480
}
