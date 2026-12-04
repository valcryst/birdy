package configmap_test

import "testing"

func TestProjectInheritance_FlagsWhatItCannotResolveSafely(t *testing.T) {
	tests := []struct {
		name, config string
		peer         int
		problem      string
	}{
		{"no template", "protocol bgp A { neighbor 10.0.0.2 as 65001; }", 0, ""},
		{"one flat template", "template bgp t { multihop 2; }\nprotocol bgp A from t { neighbor 10.0.0.2 as 65001; }", 0, ""},
		{"template without a definition", "protocol bgp A from t { neighbor 10.0.0.2 as 65001; }", 0, "the template this protocol declares from is not defined in the config"},
		{"template defined twice", "template bgp t { }\ntemplate bgp t { }\nprotocol bgp A from t { neighbor 10.0.0.2 as 65001; }", 0, "the template this protocol declares from is defined more than once"},
		{"template from another template", "template bgp base { multihop 2; }\ntemplate bgp t from base { }\nprotocol bgp A from t { neighbor 10.0.0.2 as 65001; }", 0, "the template this protocol declares from itself declares from another template, which birdy does not resolve"},
		{"template from itself", "template bgp t from t { }\nprotocol bgp A from t { neighbor 10.0.0.2 as 65001; }", 0, "the template this protocol declares from itself declares from another template, which birdy does not resolve"},
		{"two from clauses", "template bgp t { }\ntemplate bgp u { }\nprotocol bgp A from t from u { neighbor 10.0.0.2 as 65001; }", 0, "birdy reads template inheritance only from a head of the form protocol bgp NAME from TEMPLATE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			projection := projectSingleFile(t, test.config)

			if got := projection.Peers[test.peer].InheritanceProblem; got != test.problem {
				t.Errorf("InheritanceProblem = %q, want %q", got, test.problem)
			}
		})
	}
}

func TestProjectInheritance_TemplateWithAParentIsFlaggedItself(t *testing.T) {
	projection := projectSingleFile(t, "template bgp base { }\ntemplate bgp t from base { }\ntemplate bgp plain { }")

	if got, want := projection.PeerTemplates[1].InheritanceProblem, "this template declares from another template, which birdy does not resolve"; got != want {
		t.Errorf("template t problem = %q, want %q", got, want)
	}
	if got := projection.PeerTemplates[2].InheritanceProblem; got != "" {
		t.Errorf("flat template problem = %q, want none", got)
	}
}
