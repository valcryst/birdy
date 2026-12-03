package birdc

// Mode selects the BIRD control-socket dialect a Client speaks. The unset zero
// value means Mode2, so a Client built without an explicit mode keeps the BIRD
// 2.x behaviour birdy had before 3.x support; Dial never detects the dialect
// from the daemon banner, so a wrong mode stays a caller decision.
type Mode int

const (
	// Mode2 is the BIRD 2.x dialect, pinned by birdy's 2.17.1 fixtures.
	Mode2 Mode = 2

	// Mode3 is the BIRD 3.3.x dialect, verified with BIRD 3.3.4.
	Mode3 Mode = 3
)

// Valid reports whether m selects a dialect this package can parse: Mode2,
// Mode3, or the unset zero value, which every mode-aware function treats as
// Mode2.
func (m Mode) Valid() bool {
	switch m {
	case 0, Mode2, Mode3:
		return true
	}
	return false
}

// normalize maps the unset mode (zero value) onto Mode2.
func (m Mode) normalize() Mode {
	if m == 0 {
		return Mode2
	}
	return m
}
