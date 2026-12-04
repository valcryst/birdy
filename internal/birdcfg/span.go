package birdcfg

import "strconv"

// Position is a 1-based line and column plus the byte offset. Columns count bytes
// rather than runes, the way BIRD reports them, so a diagnostic points at the byte
// BIRD itself would name.
type Position struct {
	Offset int
	Line   int
	Column int
}

// Span is a half-open byte range [Start, End) in one config file.
type Span struct {
	File  string
	Start Position
	End   Position
}

// String formats the start as "path:line:column"; a span without a line prints the
// path alone.
func (s Span) String() string {
	if s.Start.Line == 0 {
		return s.File
	}
	return s.File + ":" + strconv.Itoa(s.Start.Line) + ":" + strconv.Itoa(s.Start.Column)
}
