package birdc

import (
	"fmt"
	"strconv"
	"strings"
)

// ASPathSegmentKind is the kind of one AS_PATH segment, which decides whether
// BIRD prints its AS numbers as an ordered sequence or as a set.
type ASPathSegmentKind uint8

const (
	// ASPathSequence is an ordered list of the ASes a route traversed: adjacent
	// numbers here are adjacent hops, and a repeated AS is a prepend.
	ASPathSequence ASPathSegmentKind = iota
	// ASPathSet is an unordered set of ASes. The path states no order inside it,
	// so no adjacency between its members follows from the path.
	ASPathSet
	// ASPathConfedSequence is an ordered AS_CONFED_SEQUENCE (RFC 5065 5.0): ASes
	// inside one confederation.
	ASPathConfedSequence
	// ASPathConfedSet is an unordered AS_CONFED_SET inside one confederation.
	ASPathConfedSet
)

// ASPathSegment is one segment of an AS_PATH as BIRD prints it, with prepends
// kept: an AS that prepended n times appears n times.
type ASPathSegment struct {
	Kind ASPathSegmentKind
	ASNs []int64
}

// String renders the segment the way BIRD prints it: numbers in wire order,
// bracketed by segment kind, e.g. "{1 2}", "(3 4)" or "({5 6})".
func (s ASPathSegment) String() string {
	open, closed := "", ""
	switch s.Kind {
	case ASPathSet:
		open, closed = "{", "}"
	case ASPathConfedSequence:
		open, closed = "(", ")"
	case ASPathConfedSet:
		open, closed = "({", "})"
	}
	numbers := make([]string, 0, len(s.ASNs))
	for _, asn := range s.ASNs {
		numbers = append(numbers, strconv.FormatInt(asn, 10))
	}
	return open + strings.Join(numbers, " ") + closed
}

// ASPath is one route's AS_PATH as BIRD printed it in a route's attribute block.
type ASPath struct {
	// Segments is the path in the order BIRD printed it, so prepends survive.
	// Empty when BIRD printed no path or cut it off; Truncated tells them apart.
	Segments []ASPathSegment
	// Truncated reports that BIRD cut the path short for its print buffer and
	// ended it with "...". The cut can fall inside a number, so a truncated path
	// yields no segments rather than a guessed AS.
	Truncated bool
}

// String renders the path the way BIRD prints it, segments separated by spaces.
func (p ASPath) String() string {
	parts := make([]string, 0, len(p.Segments))
	for _, segment := range p.Segments {
		parts = append(parts, segment.String())
	}
	return strings.Join(parts, " ")
}

// SelectionLength is the length BIRD's best-path comparison uses
// (as_path_getlen in lib/a-path.c): every AS of a sequence counts, a whole AS_SET
// counts once whatever its size, and confederation segments count nothing. It
// reports false for a truncated path, whose length the printed text cannot give.
func (p ASPath) SelectionLength() (int, bool) {
	if p.Truncated {
		return 0, false
	}
	length := 0
	for _, segment := range p.Segments {
		switch segment.Kind {
		case ASPathSequence:
			length += len(segment.ASNs)
		case ASPathSet:
			length++
		}
	}
	return length, true
}

// ParseASPathLine reads the AS_PATH out of one line of a route's attribute block
// and reports whether the line carries one. Both spellings BIRD prints are
// accepted, BIRD 3's "bgp_path:" and BIRD 2's "BGP.as_path:", because a federated
// read is answered by a target whose dialect the caller cannot know. A value
// birdy cannot read is reported as not an AS path.
func ParseASPathLine(line string) (ASPath, bool) {
	name, value, found := strings.Cut(line, ":")
	if !found {
		return ASPath{}, false
	}
	switch strings.TrimSpace(name) {
	case "bgp_path", "BGP.as_path":
		path, err := parseASPath(strings.TrimSpace(value))
		if err != nil {
			return ASPath{}, false
		}
		return path, true
	}
	return ASPath{}, false
}

// asPathTruncationMark is what as_path_format writes when the path did not fit
// the buffer it prints into (lib/a-path.c).
const asPathTruncationMark = "..."

// parseASPath reads the text as_path_format prints: AS numbers separated by
// spaces, an AS_SET in "{...}", and the confederation forms "(...)" and "({...})".
func parseASPath(text string) (ASPath, error) {
	if strings.HasSuffix(text, asPathTruncationMark) {
		return ASPath{Truncated: true}, nil
	}
	var path ASPath
	var sequence []int64
	for i := 0; i < len(text); {
		switch {
		case text[i] == ' ':
			i++
		case text[i] == '{' || text[i] == '(':
			if len(sequence) > 0 {
				path.Segments = append(path.Segments, ASPathSegment{Kind: ASPathSequence, ASNs: sequence})
				sequence = nil
			}
			segment, next, err := parseASPathSegment(text, i)
			if err != nil {
				return ASPath{}, err
			}
			path.Segments = append(path.Segments, segment)
			i = next
		default:
			asn, next, err := parseASPathNumber(text, i)
			if err != nil {
				return ASPath{}, err
			}
			sequence = append(sequence, asn)
			i = next
		}
	}
	if len(sequence) > 0 {
		path.Segments = append(path.Segments, ASPathSegment{Kind: ASPathSequence, ASNs: sequence})
	}
	return path, nil
}

// parseASPathSegment reads the bracketed segment that starts at text[i] and
// returns it with the index just past its closing bracket.
func parseASPathSegment(text string, i int) (ASPathSegment, int, error) {
	start, closed, kind := i+1, "}", ASPathSet
	if text[i] == '(' {
		start, closed, kind = i+1, ")", ASPathConfedSequence
		if strings.HasPrefix(text[i:], "({") {
			start, closed, kind = i+2, "})", ASPathConfedSet
		}
	}
	end := strings.Index(text[start:], closed)
	if end < 0 {
		return ASPathSegment{}, 0, fmt.Errorf("birdc: unterminated AS path segment in %q", text)
	}
	asns, err := parseASNumbers(text[start : start+end])
	if err != nil {
		return ASPathSegment{}, 0, err
	}
	return ASPathSegment{Kind: kind, ASNs: asns}, start + end + len(closed), nil
}

func parseASPathNumber(text string, i int) (int64, int, error) {
	end := i
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == i {
		return 0, 0, fmt.Errorf("birdc: unexpected %q in AS path %q", text[i], text)
	}
	asn, err := strconv.ParseInt(text[i:end], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("birdc: AS number in AS path %q: %w", text, err)
	}
	return asn, end, nil
}

// parseASNumbers reads the space-separated AS numbers inside one bracketed
// segment. An empty segment is an error: BIRD never prints one.
func parseASNumbers(text string) ([]int64, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil, fmt.Errorf("birdc: empty AS path segment")
	}
	asns := make([]int64, 0, len(fields))
	for _, field := range fields {
		asn, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("birdc: AS number %q in AS path segment: %w", field, err)
		}
		asns = append(asns, asn)
	}
	return asns, nil
}
