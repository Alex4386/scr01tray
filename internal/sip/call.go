package sip

// State is where the one SIP call is.
type State int

const (
	Idle State = iota
	// OutPreparing: an INVITE from SIP was accepted; Android is asked to dial (the
	// LTE hold may come first).
	OutPreparing
	// OutDialing: Android's call is up (ACTIVE in Android's terms, dialing really).
	OutDialing
	// OutAlerting: the far phone rings.
	OutAlerting
	// OutConnected: 200 OK sent, waiting for the ACK.
	OutConnected
	// InRinging: a VoLTE call rings and SIP branches are being invited.
	InRinging
	// InAnswering: a branch answered; Android answers and media comes.
	InAnswering
	// Connected: both legs carry audio.
	Connected
)

var stateNames = [...]string{"idle", "out-preparing", "out-dialing", "out-alerting", "out-connected",
	"in-ringing", "in-answering", "connected"}

func (s State) String() string {
	if int(s) < len(stateNames) {
		return stateNames[s]
	}
	return "unknown"
}

// Event is what happened.
type Event int

const (
	// EvAndroidActive: Android reports the call ACTIVE (dialing or answered).
	EvAndroidActive Event = iota
	// EvAndroidIdle: Android's call ended.
	EvAndroidIdle
	EvPreciseAlerting
	EvPreciseActive
	// EvNoPrecise: the precise call state can't be read: answer at media start.
	EvNoPrecise
	// EvMediaStarted: the first RTP from the IMS leg reached the bridge.
	EvMediaStarted
	EvAck
	EvAckTimeout
	// EvCancel: the SIP caller cancelled its INVITE.
	EvCancel
	// EvBye: the SIP peer hung up.
	EvBye
	// EvBranchAnswered: an invited branch sent 2xx.
	EvBranchAnswered
	// EvBranchesFailed: every invited branch ended without 2xx.
	EvBranchesFailed
	// EvNoMediaTimeout: answered, but no media came in time.
	EvNoMediaTimeout
	// EvMediaTimeout: no RTP from the SIP peer for long, or the call's maximum length.
	EvMediaTimeout
	// EvPlaceFailed: Android refused to dial.
	EvPlaceFailed
	// EvStop: SIP is turned off or stops.
	EvStop
)

// Action is what the driver does, in order.
type Action int

const (
	// ActStartPoller starts reading the precise call state.
	ActStartPoller Action = iota
	ActStopPoller
	// ActJoinMedia attaches the bridge to the call's audio (it waits for media).
	ActJoinMedia
	// ActRinging sends 180 to the SIP caller.
	ActRinging
	// ActProgress sends 183 with our SDP (early media).
	ActProgress
	// ActOK sends 200 with our SDP, retransmitted until the ACK.
	ActOK
	// ActFinal answers the SIP caller with a final failure from Android's cause.
	ActFinal
	// ActTerminated answers the CANCEL 200 and the INVITE 487.
	ActTerminated
	// ActStartUplink lets SIP audio into the VoLTE call.
	ActStartUplink
	ActBye
	// ActEndCall ends Android's call.
	ActEndCall
	// ActAnswer answers Android's ringing call.
	ActAnswer
	// ActAckBranch ACKs the answering branch; ActCancelBranches cancels the others,
	// or all of them when none answered.
	ActAckBranch
	ActCancelBranches
	// ActStopMedia detaches the bridge.
	ActStopMedia
)

// Call is the SIP call's state and what the driver must remember with it.
type Call struct {
	State State
	// Outgoing: SIP placed the call.
	Outgoing bool
	sent180  bool
	sent183  bool
	// fallback: no precise state: answer at media start.
	fallback bool
	media    bool
}

// NewOutgoing is a call for an accepted INVITE: the driver sends 100 and dials.
func NewOutgoing() *Call { return &Call{State: OutPreparing, Outgoing: true} }

// NewIncoming is a ringing VoLTE call the driver invites the SIP targets to.
func NewIncoming() *Call { return &Call{State: InRinging} }

// Done reports the call is over.
func (c *Call) Done() bool { return c.State == Idle }

// Next takes an event and says what to do. Events that do not apply change nothing.
func (c *Call) Next(ev Event) []Action {
	if ev == EvStop {
		return c.stop()
	}
	switch c.State {
	case OutPreparing:
		switch ev {
		case EvAndroidActive:
			c.State = OutDialing
			return []Action{ActStartPoller, ActJoinMedia}
		case EvCancel:
			c.State = Idle
			return []Action{ActTerminated, ActEndCall}
		case EvAndroidIdle, EvPlaceFailed:
			c.State = Idle
			return []Action{ActFinal}
		}
	case OutDialing, OutAlerting:
		switch ev {
		case EvPreciseAlerting:
			c.State = OutAlerting
			if !c.sent180 && !c.sent183 {
				c.sent180 = true
				return []Action{ActRinging}
			}
		case EvNoPrecise:
			c.fallback = true
			if c.media {
				c.State = OutConnected
				return []Action{ActStopPoller, ActOK}
			}
		case EvMediaStarted:
			c.media = true
			var actions []Action
			if !c.sent183 {
				c.sent183 = true
				actions = append(actions, ActProgress)
			}
			if c.fallback {
				c.State = OutConnected
				actions = append(actions, ActStopPoller, ActOK)
			}
			return actions
		case EvPreciseActive:
			c.State = OutConnected
			return []Action{ActStopPoller, ActOK}
		case EvCancel, EvBye:
			// A BYE on the early dialog (RFC 3261 section 15, after our 180/183) ends
			// the call as a CANCEL does: the INVITE gets its 487, Android's call ends.
			c.State = Idle
			return []Action{ActStopPoller, ActTerminated, ActStopMedia, ActEndCall}
		case EvAndroidIdle:
			c.State = Idle
			return []Action{ActStopPoller, ActStopMedia, ActFinal}
		}
	case OutConnected:
		switch ev {
		case EvAck:
			c.State = Connected
			return []Action{ActStartUplink}
		case EvAckTimeout:
			c.State = Idle
			return []Action{ActBye, ActStopMedia, ActEndCall}
		case EvBye:
			c.State = Idle
			return []Action{ActStopMedia, ActEndCall}
		case EvAndroidIdle:
			c.State = Idle
			return []Action{ActBye, ActStopMedia}
		}
	case InRinging:
		switch ev {
		case EvBranchAnswered:
			c.State = InAnswering
			return []Action{ActAckBranch, ActCancelBranches, ActAnswer}
		case EvAndroidActive, EvAndroidIdle:
			// Answered elsewhere (an app, auto-answer), or the caller gave up.
			c.State = Idle
			return []Action{ActCancelBranches}
		case EvBranchesFailed:
			c.State = Idle
			return nil
		}
	case InAnswering:
		switch ev {
		case EvAndroidActive:
			if !c.media {
				return []Action{ActJoinMedia}
			}
		case EvMediaStarted:
			c.media = true
			c.State = Connected
			return []Action{ActStartUplink}
		case EvNoMediaTimeout:
			c.State = Idle
			return []Action{ActBye, ActStopMedia, ActEndCall}
		case EvAndroidIdle:
			c.State = Idle
			return []Action{ActBye, ActStopMedia}
		case EvBye:
			c.State = Idle
			return []Action{ActStopMedia, ActEndCall}
		}
	case Connected:
		switch ev {
		case EvBye:
			c.State = Idle
			return []Action{ActStopMedia, ActEndCall}
		case EvAndroidIdle:
			c.State = Idle
			return []Action{ActBye, ActStopMedia}
		case EvMediaTimeout:
			c.State = Idle
			return []Action{ActBye, ActStopMedia, ActEndCall}
		case EvMediaStarted:
			c.media = true
		}
	}
	return nil
}

// stop ends the call because SIP stops: the VoLTE call is never left up.
func (c *Call) stop() []Action {
	state := c.State
	c.State = Idle
	switch state {
	case OutPreparing:
		return []Action{ActFinal, ActEndCall}
	case OutDialing, OutAlerting:
		return []Action{ActStopPoller, ActFinal, ActStopMedia, ActEndCall}
	case OutConnected, InAnswering, Connected:
		return []Action{ActStopPoller, ActBye, ActStopMedia, ActEndCall}
	case InRinging:
		return []Action{ActCancelBranches}
	}
	return nil
}
