package web

import "testing"

func TestBGPSessionRoleLabelReadsWhatBIRDReported(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sessionType string
		neighborAS  string
		localAS     string
		want        string
	}{
		{name: "BIRD names an internal session", sessionType: "internal multihop AS4", neighborAS: "702", localAS: "197269", want: "iBGP"},
		{name: "BIRD names an external session", sessionType: "external AS4", neighborAS: "702", localAS: "197269", want: "eBGP"},
		{name: "the session line outranks an equal AS pair", sessionType: "external AS4", neighborAS: "197269", localAS: "197269", want: "eBGP"},
		{name: "the session line outranks a differing AS pair", sessionType: "internal AS4", neighborAS: "702", localAS: "197269", want: "iBGP"},
		{name: "equal AS numbers without a session line", neighborAS: "197269", localAS: "197269", want: "iBGP"},
		{name: "different AS numbers without a session line", neighborAS: "3209", localAS: "197269", want: "eBGP"},
		{name: "one AS number missing", neighborAS: "3209", want: ""},
		{name: "zero is no observed AS", neighborAS: "0", localAS: "197269", want: ""},
		{name: "a name is no observed AS", neighborAS: "AS3209", localAS: "197269", want: ""},
		{name: "nothing observed", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, note := bgpSessionRoleLabel(tc.sessionType, tc.neighborAS, tc.localAS)
			if got != tc.want {
				t.Fatalf("bgpSessionRoleLabel(%q, %q, %q) = %q, want %q",
					tc.sessionType, tc.neighborAS, tc.localAS, got, tc.want)
			}
			if note == "" {
				t.Error("the row needs a reason for its role cell")
			}
		})
	}
}
