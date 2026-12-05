package configmap_test

import (
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const filterWriteConfig = `router id 10.0.0.1;
include "bgp.d/*.conf";
`

// A create lands in front of the chosen file's first statement and an update
// replaces only the body where the block stands: the head and every byte around
// the body stay as they are.
func TestApplyDraftWritesFilterCreateAndUpdate(t *testing.T) {
	files := map[string]string{
		"bird.conf":           filterWriteConfig,
		"bgp.d/verizon.conf":  "filter lab_in {\n  # keep this note\n  accept;\n}\n",
		"bgp.d/vodafone.conf": "",
	}

	runWriteCases(t, []writeCase{
		{
			name:  "create in front of the entry file's first statement",
			files: files,
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "lab_new", Kind: configmap.ChangeCreate,
				Body: pointer("  if net = 192.0.2.0/24 then accept;\n  reject;"),
			}}},
			want: map[string]string{
				"bird.conf": "filter lab_new {\n  if net = 192.0.2.0/24 then accept;\n  reject;\n}\n\n" + filterWriteConfig,
			},
		},
		{
			name:  "update replaces the body and keeps the head",
			files: files,
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "lab_in", Kind: configmap.ChangeUpdate,
				Body: pointer("# changed\n  reject;"),
			}}},
			want: map[string]string{
				"bgp.d/verizon.conf": "filter lab_in {\n# changed\n  reject;\n}\n",
			},
		},
	})
}

// A create names the file it goes into by the path the parser reports, which is
// what the form posts; the block lands in front of that file's first statement.
func TestApplyDraftWritesFilterCreateIntoTheChosenFile(t *testing.T) {
	files := map[string]string{
		"bird.conf":           filterWriteConfig,
		"bgp.d/vodafone.conf": "",
	}
	parsed, root := parseConfigFiles(t, files)
	var target string
	for _, file := range parsed.Files {
		if strings.HasSuffix(file.Source.Path, "/bgp.d/vodafone.conf") {
			target = file.Source.Path
		}
	}
	if target == "" {
		t.Fatal("the parsed config has no bgp.d/vodafone.conf")
	}

	candidate := applyDraft(t, parsed, root, configmap.Draft{Policies: []configmap.PolicyDraft{{
		Name: "lab_new", Kind: configmap.ChangeCreate, File: target,
		Body: pointer("  accept;"),
	}}})

	want := "filter lab_new {\n  accept;\n}\n\n"
	if got := candidate["bgp.d/vodafone.conf"]; got != want {
		t.Errorf("bgp.d/vodafone.conf after the draft:\n%s\nwant:\n%s", got, want)
	}
}

func TestApplyDraftRefusesAFilterBodyItCannotWrite(t *testing.T) {
	files := map[string]string{
		"bird.conf":           "filter lab_in {\n  accept;\n}\n",
		"bgp.d/vodafone.conf": "",
	}
	runRefusalCases(t, []refusalCase{
		{
			name:  "body that closes the block and writes a protocol outside it",
			files: files,
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "lab_in", Kind: configmap.ChangeUpdate,
				Body: pointer("accept;\n}\nprotocol bgp evil { neighbor 192.0.2.1 as 65000; }\nfilter tail {"),
			}}},
			reason: "the body closes the filter block and writes outside it",
		},
		{
			name:  "body that is not filter statements",
			files: files,
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "lab_in", Kind: configmap.ChangeUpdate,
				Body: pointer("if then"),
			}}},
			reason: "the body does not parse as filter statements",
		},
		{
			name:  "create in a file the config does not read",
			files: files,
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "lab_out", Kind: configmap.ChangeCreate, File: "/bgp.d/other.conf",
				Body: pointer("accept;"),
			}}},
			reason: "the draft names a file the config does not read",
		},
	})
}
