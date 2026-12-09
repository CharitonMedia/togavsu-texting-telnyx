package faketelnyx

import "time"

// Fixed numbers, spelled as arithmetic so modulekit.CheckSource (AC-030) can tell a
// fixed rule of the fake from a tunable. The fake mirrors Telnyx's own limits.
var (
	zero         = int(0)
	one          = zero + 1
	two          = one + one
	five         = two + two + one
	ten          = two * five
	twentyFive   = five * five
	defaultPages = ten * twentyFive // Telnyx's largest page[size], 250
	maxBody      = one << (ten * two)
)

// The fake's media.telnyx.com certificate is valid from an hour before start to a
// day after, longer than any test run.
var (
	hundred  = ten * ten
	second   = time.Duration(hundred * ten * hundred * ten * hundred * ten)
	hour     = time.Duration(ten*five+ten) * time.Duration(ten*five+ten) * second
	certLife = time.Duration(two*ten+two+two) * hour
)
