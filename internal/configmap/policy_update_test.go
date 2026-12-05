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

// A structured filter names the config's own sets and helpers, so it has to be read
// after the declarations above it and before the BGP blocks that name it.
func TestApplyDraftPlacesStructuredFiltersInFrontOfTheBGPSessions(t *testing.T) {
	const templateAndPeer = `define BOGONS_V4 = [ 10.0.0.0/8+, 192.0.2.0/24+ ];

template bgp upstream {
  local as 65547;
  multihop 2;
}

protocol bgp AS702_SR3_V4 from upstream {
  neighbor 10.77.3.3 as 702;
}
`
	const definitionsOnly = `router id 10.0.0.1;
define BOGONS_V4 = [ 10.0.0.0/8+ ];
`
	const peerOnly = `protocol bgp AS702_SR3_V4 {
  local as 65547;
  neighbor 10.77.3.3 as 702;
}
`
	const deviceRoaThenPeer = `protocol device {
  scan time 10;
}

roa4 table r4;

protocol bgp AS702_SR3_V4 {
  local as 65547;
  neighbor 10.77.3.3 as 702;
}
`
	const routeSourcesOnly = `protocol device { }

roa4 table r4;

protocol rpki {
  roa4 { table r4; };
  remote 10.99.0.30 port 3323;
}
`

	rovBody := pointer("  if roa_check(r4, net, bgp_path.last_nonaggregated) = ROA_INVALID then reject;\n  accept;")
	rovFilter := "filter IMPORT_ROV {\n  if roa_check(r4, net, bgp_path.last_nonaggregated) = ROA_INVALID then reject;\n  accept;\n}\n"

	runWriteCases(t, []writeCase{
		{
			name:  "in front of the first template, behind the definitions above it",
			files: birdConf(templateAndPeer),
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "IMPORT_BOGONS", Kind: configmap.ChangeCreate, Structured: true,
				Body: pointer("  if net ~ BOGONS_V4 then reject;\n  accept;"),
			}}},
			want: birdConf(with(templateAndPeer, "template bgp upstream {",
				"filter IMPORT_BOGONS {\n  if net ~ BOGONS_V4 then reject;\n  accept;\n}\n\ntemplate bgp upstream {")),
		},
		{
			name:  "in front of the first BGP protocol, behind the device and the ROA table it reads",
			files: birdConf(deviceRoaThenPeer),
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "IMPORT_ROV", Kind: configmap.ChangeCreate, Structured: true,
				Body: rovBody,
			}}},
			want: birdConf(with(deviceRoaThenPeer, "protocol bgp AS702_SR3_V4 {", rovFilter+"\nprotocol bgp AS702_SR3_V4 {")),
		},
		{
			name:  "behind the definition the same draft creates at its anchor",
			files: birdConf(peerOnly),
			draft: configmap.Draft{
				Policies: []configmap.PolicyDraft{{
					Name: "IMPORT_BOGONS", Kind: configmap.ChangeCreate, Structured: true,
					Body: pointer("  if bgp_path ~ CUSTOMER_AS then reject;\n  accept;"),
				}},
				ASSets: []configmap.SetDraft{{Name: "CUSTOMER_AS", Kind: configmap.ChangeCreate, Entries: []string{"64500", "64501..64510"}}},
			},
			want: birdConf(with(peerOnly, "protocol bgp AS702_SR3_V4 {",
				"define CUSTOMER_AS = [ 64500, 64501..64510 ];\nfilter IMPORT_BOGONS {\n  if bgp_path ~ CUSTOMER_AS then reject;\n  accept;\n}\n\nprotocol bgp AS702_SR3_V4 {")),
		},
		{
			name:  "behind the last statement of a file that holds only definitions",
			files: birdConf(definitionsOnly),
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "IMPORT_BOGONS", Kind: configmap.ChangeCreate, Structured: true,
				Body: pointer("  if net ~ BOGONS_V4 then reject;\n  accept;"),
			}}},
			want: birdConf(definitionsOnly + "\nfilter IMPORT_BOGONS {\n  if net ~ BOGONS_V4 then reject;\n  accept;\n}\n"),
		},
		{
			name:  "behind the last statement of an entry file that holds only includes",
			files: birdConf(filterWriteConfig),
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "IMPORT_BOGONS", Kind: configmap.ChangeCreate, Structured: true,
				Body: pointer("  accept;"),
			}}},
			want: birdConf(filterWriteConfig + "\nfilter IMPORT_BOGONS {\n  accept;\n}\n"),
		},
		{
			name:  "behind the last statement of a file whose protocols feed no channels",
			files: birdConf(routeSourcesOnly),
			draft: configmap.Draft{Policies: []configmap.PolicyDraft{{
				Name: "IMPORT_ROV", Kind: configmap.ChangeCreate, Structured: true,
				Body: rovBody,
			}}},
			want: birdConf(routeSourcesOnly + "\n" + rovFilter),
		},
	})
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
