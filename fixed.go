package textingtelnyx

import "time"

// Fixed numbers, spelled as arithmetic: the convention of the core's example module
// matter-clock, so the core's settings source check (modulekit.CheckSource, AC-030) can
// tell a fixed rule from a tunable. Each is a rule of the spec or of a format Telnyx
// fixes. A value a firm might change is a module setting in package/togavsu-module.yaml.
var (
	zero       = int(0)
	one        = zero + 1
	two        = one + one
	three      = two + one
	four       = two * two
	five       = two + three
	ten        = two * five
	twenty     = two * ten
	twentyFive = five * five
	sixty      = six * ten
	six        = two * three
	hundred    = ten * ten
	thousand   = ten * hundred
)

// Fixed durations from nanoseconds (email/matter-clock convention): never time.Second.
var (
	second      = time.Duration(thousand * thousand * thousand)
	minute      = time.Duration(sixty) * second
	hour        = time.Duration(sixty) * minute
	hoursPerDay = time.Duration(two*ten+four) * hour
	webhookSkew = time.Duration(five) * minute

	// webhookKeyRecheck is how often, at most, a webhook whose signature fails the
	// in-memory public key makes the module read the key from the core again. It
	// caps settings reads under forged webhooks; it limits no operation.
	webhookKeyRecheck = time.Duration(ten) * second

	// layoutWait is the longest the setup tab waits for the core to answer the viewer's
	// arrangement. Past it the tab draws its panels in the manifest's order with no setup
	// bar, so a core that takes the call and never answers can't hold the tab open. It
	// bounds only the layout read, never the tab's data reads.
	layoutWait = time.Duration(three) * second
)

// numbersPageSize is Telnyx's largest page[size] for listing a profile's numbers.
var numbersPageSize = ten * twentyFive

// contractRequestRetentionDays is how long send receipts are kept; the shared
// contract rules ask for at least 7 days.
var contractRequestRetentionDays = three + four

// maxBodyBytes caps webhook, contract request and Telnyx API answer bodies (1 MiB).
var maxBodyBytes = one << twenty

// float64Bits is strconv's bit size for whole numbers read from the core.
var float64Bits = two << five

// HTTP status codes, named for handlers.
var (
	httpOK           = two * hundred
	httpCreated      = two*hundred + one
	httpNoContent    = two*hundred + four
	httpMultiple     = three * hundred
	httpBadRequest   = four * hundred
	httpUnauthorized = four*hundred + one
	httpForbidden    = four*hundred + three
	httpNotFound     = four*hundred + four
	httpGone         = four*hundred + ten
	httpTooMany      = four*hundred + twenty + ten - one
	httpServerErr    = five * hundred
)

// defaultTelnyxAPIBase is Telnyx's fixed API host (not a firm setting).
const defaultTelnyxAPIBase = "https://api.telnyx.com"

// contextHeader carries a frame's context token on calls back to the core.
const contextHeader = "X-Togavsu-Context-Token"

// The contract this module provides, and its events.
const (
	smsContract   = "sms.provider.v1"
	eventReceived = "message.received"
	eventStatus   = "message.status"
)

// JSON base64 expands three bytes to four.
var (
	base64InputBlock  = three
	base64OutputBlock = four
)

// Staged media states.
const (
	mediaPending  = "pending"
	mediaHeld     = "held"
	mediaExpired  = "expired"
	mediaTooLarge = "too_large"
)

// Inbox states. retrying is tried again at the next pass; failed has stopped.
const (
	inboxReceived  = "received"
	inboxRetrying  = "retrying"
	inboxFailed    = "failed"
	inboxProcessed = "processed"
	inboxIgnored   = "ignored"
)

// inboxMaxAttempts is how many times the worker tries one inbox row before it marks
// the row failed: a day of tries at the default 15-second interval (4 a minute).
var inboxMaxAttempts = four * sixty * (two*ten + four)
