package account

// ponytail: no O_NOFOLLOW on Windows; cairn-desk reads accounts there but
// never links them (cairn, which does, is Unix only).
const (
	oNoFollow = 0
	oNonBlock = 0
)
