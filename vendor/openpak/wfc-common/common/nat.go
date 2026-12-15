package common

const (
	NATClassUnknown  = "unknown"
	NATClassOpen     = "open"
	NATClassModerate = "moderate"
	NATClassStrict   = "strict"
)

// NormalizeNATClass returns one of the canonical NAT class strings, falling back to NATClassUnknown.
func NormalizeNATClass(c string) string {
	switch c {
	case NATClassOpen, NATClassModerate, NATClassStrict:
		return c
	default:
		return NATClassUnknown
	}
}

// MergeNATClass combines an existing NAT class with a newly observed one.
// Unknown never overwrites a known class; strict is retained once observed on the session.
func MergeNATClass(existing, incoming string) string {
	cur := NormalizeNATClass(existing)
	next := NormalizeNATClass(incoming)
	if next == NATClassUnknown {
		return cur
	}
	if cur == NATClassStrict {
		return NATClassStrict
	}
	return next
}

// NATCompatible reports whether two peers with the given NAT classes are expected
// to connect via NATNEG. Same-LAN peers are always compatible, unknown fails open,
// and strict x strict / strict x moderate pairs are refused.
func NATCompatible(a, b string, sameLAN bool) bool {
	if sameLAN {
		return true
	}
	na, nb := NormalizeNATClass(a), NormalizeNATClass(b)
	if na == NATClassUnknown || nb == NATClassUnknown {
		return true
	}
	if na == NATClassStrict && (nb == NATClassStrict || nb == NATClassModerate) {
		return false
	}
	if nb == NATClassStrict && (na == NATClassStrict || na == NATClassModerate) {
		return false
	}
	return true
}
