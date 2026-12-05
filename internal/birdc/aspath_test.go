package birdc

import (
	"slices"
	"testing"
)

func TestParseASPathLine(t *testing.T) {
	tests := []struct {
		name          string
		line          string
		wantPath      string
		wantKinds     []ASPathSegmentKind
		wantTruncated bool
	}{
		{
			name:      "prepends stay in the sequence",
			line:      "bgp_path: 64496 64500 64500 64500",
			wantPath:  "64496 64500 64500 64500",
			wantKinds: []ASPathSegmentKind{ASPathSequence},
		},
		{
			// A set is unordered, so its members stay one bracketed segment; the
			// confederation forms use their own brackets.
			name:      "sets keep their brackets and position",
			line:      "bgp_path: 64496 {64500 64501} ({64502 64503}) 64504",
			wantPath:  "64496 {64500 64501} ({64502 64503}) 64504",
			wantKinds: []ASPathSegmentKind{ASPathSequence, ASPathSet, ASPathConfedSet, ASPathSequence},
		},
		{
			name:      "BIRD 2 spelling",
			line:      "BGP.as_path: 64496 64500",
			wantPath:  "64496 64500",
			wantKinds: []ASPathSegmentKind{ASPathSequence},
		},
		{
			// The cut can fall inside a number, so the tail is not an ASN.
			name:          "a truncated path claims no segment",
			line:          "bgp_path: 64496 64500 64...",
			wantTruncated: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, ok := ParseASPathLine(tt.line)
			if !ok {
				t.Fatalf("ParseASPathLine(%q) did not read an AS path", tt.line)
			}
			if path.Truncated != tt.wantTruncated {
				t.Errorf("Truncated = %t, want %t", path.Truncated, tt.wantTruncated)
			}
			if got := path.String(); got != tt.wantPath {
				t.Errorf("path = %q, want %q", got, tt.wantPath)
			}
			kinds := make([]ASPathSegmentKind, 0, len(path.Segments))
			for _, segment := range path.Segments {
				kinds = append(kinds, segment.Kind)
			}
			if !slices.Equal(kinds, tt.wantKinds) {
				t.Errorf("segment kinds = %v, want %v", kinds, tt.wantKinds)
			}
		})
	}
}
