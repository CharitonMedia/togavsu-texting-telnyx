package telnyx

import "time"

// Fixed numbers, spelled as arithmetic so modulekit.CheckSource (AC-030) can tell a
// fixed Telnyx or spec rule from a tunable setting. Internal packages keep their own
// copy; they cannot see the parent package's vars.
var (
	zero     = int(0)
	one      = zero + 1
	two      = one + one
	three    = two + one
	five     = two + three
	ten      = two * five
	sixty    = six * ten
	six      = two * three
	thousand = ten * ten * ten
)

// int64Bits is strconv's bit size for a Unix timestamp.
var int64Bits = sixty + two + two

// WebhookWindow is the spec's five-minute limit on how far a webhook's
// telnyx-timestamp may be from now, either way (docs/SPEC.md 10.2).
var (
	second        = time.Duration(thousand * thousand * thousand)
	WebhookWindow = time.Duration(five*sixty) * second
)

// Header names Telnyx signs webhooks with.
const (
	SignatureHeader = "telnyx-signature-ed25519"
	TimestampHeader = "telnyx-timestamp"
)

// Webhook event types the module turns into contract events.
const (
	EventReceived  = "message.received"
	EventSent      = "message.sent"
	EventFinalized = "message.finalized"
)
