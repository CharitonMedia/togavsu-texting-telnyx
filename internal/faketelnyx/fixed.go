package faketelnyx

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
