package configmap_test

import (
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

const (
	policyFormReason  = "birdy rewrites only all, none and filter NAME; this form of the option stays as written"
	duplicateReason   = "the option is set more than once in this block"
	commentReason     = "the statement carries a comment birdy would drop"
	includeReason     = "an include in this block may state or change the policy, which birdy does not read"
	templateChainText = "the template this protocol declares from itself declares from another template, which birdy does not resolve"

	markerChannelReason    = "the filter states another channel direction in its body, and a generated policy filter belongs only to the channel it states"
	markerUnreadableReason = "the filter's body states a channel marker birdy cannot read, so no channel may reference it"
)

const multicastFirstConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 multicast {
    import all;
    export all;
  };
  ipv4 {
    import all;
  };
}
`

const multicastOnlyConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 multicast {
    import all;
  };
}
`

const commentedChannelConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 /* unicast */ { import all; export all; } /* end */;
}
`

// The closing brace inside the comment must not be taken for the end of the block.
const commentedBraceConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 { import all; } /*
  }
*/;
}
`

const effectivePolicyConfig = `template bgp subprefixed {
  ipv4 { export in 10.0.0.0/8 all; };
}

template bgp filtered {
  ipv4 { export where net.len < 25; import all; };
}

template bgp chained from filtered {
}

template bgp plain {
  ipv4 { import all; export all; };
}

protocol bgp OWN_ALL from subprefixed {
  neighbor 10.0.0.2 as 65001;
  ipv4 { export all; };
}

protocol bgp INHERITS_WHERE from filtered {
  neighbor 10.0.0.3 as 65001;
}

protocol bgp OVERRIDES_WHERE from filtered {
  neighbor 10.0.0.4 as 65001;
  ipv4 { export all; };
}

protocol bgp CHAINED from chained {
  neighbor 10.0.0.5 as 65001;
}

protocol bgp PLAIN from plain {
  neighbor 10.0.0.6 as 65001;
}
`

func channelOf(body string) string {
	return "protocol bgp P {\n  neighbor 10.0.0.2 as 65001;\n  ipv4 { " + body + " };\n}\n"
}

func importNone(peer string) configmap.Draft {
	return channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", Import: filterNone})
}

func exportNone(peer string) configmap.Draft {
	return channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", Export: filterNone})
}

func importLimit(peer string) configmap.Draft {
	limit := int64(5)
	return channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", ImportLimit: &limit})
}

func TestApplyDraftPeerChannel_WritesOnlyTheUnicastChannel(t *testing.T) {
	forward := channelOf("import all;") + "\nfilter F { accept; }\n"
	backward := "filter F { accept; }\n\n" + channelOf("import all;")
	namedF := channelDraftFor("P", configmap.ChannelDraft{Family: "ipv4", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "F"}})

	runWriteCases(t, []writeCase{
		{
			name: "multicast block precedes the unicast block", files: birdConf(multicastFirstConfig), draft: importNone("P"),
			want: birdConf(with(multicastFirstConfig, "    import all;\n  };\n}\n", "    import none;\n  };\n}\n")),
		},
		{
			name: "multicast is the only block", files: birdConf(multicastOnlyConfig), draft: importNone("P"),
			want: birdConf(with(multicastOnlyConfig, "  };\n}\n", "  };\n  ipv4 {\n    import none;\n  };\n}\n")),
		},
		{
			name: "comments sit between the tokens", files: birdConf(commentedChannelConfig), draft: importNone("P"),
			want: birdConf(with(commentedChannelConfig, "{ import all;", "{ import none;")),
		},
		{
			name: "brace inside a comment after the block", files: birdConf(commentedBraceConfig), draft: exportNone("P"),
			want: birdConf(with(commentedBraceConfig, "import all; }", "import all; export none; }")),
		},
		{
			name: "filter declared above the peer", files: birdConf(backward), draft: namedF,
			want: birdConf(with(backward, "import all;", "import filter F;")),
		},
		{
			name: "template override of a clean template statement", files: birdConf(effectivePolicyConfig), draft: exportNone("PLAIN"),
			want: birdConf(with(effectivePolicyConfig, "neighbor 10.0.0.6 as 65001;\n", "neighbor 10.0.0.6 as 65001;\n  ipv4 {\n    export none;\n  };\n")),
		},
		{
			name: "local statement that masks an inherited where", files: birdConf(effectivePolicyConfig), draft: exportNone("OVERRIDES_WHERE"),
			want: birdConf(with(effectivePolicyConfig, "10.0.0.4 as 65001;\n  ipv4 { export all; };", "10.0.0.4 as 65001;\n  ipv4 { export none; };")),
		},
		{
			name: "limit beside an inherited export in", files: birdConf(effectivePolicyConfig), draft: importLimit("OWN_ALL"),
			want: birdConf(with(effectivePolicyConfig, "10.0.0.2 as 65001;\n  ipv4 { export all; };", "10.0.0.2 as 65001;\n  ipv4 { export all; import limit 5; };")),
		},
	})
	runRefusalCases(t, []refusalCase{
		{
			name: "filter declared below the peer", files: birdConf(forward), draft: namedF,
			reason: "the filter is declared after this protocol, and BIRD resolves a filter name only above the statement that uses it",
		},
		{
			name: "limit beside an unresolved template chain", files: birdConf(effectivePolicyConfig), draft: importLimit("CHAINED"),
			reason: templateChainText,
		},
	})
}

func TestApplyDraftPeerChannel_RefusesWhatItCannotReadAsOnePolicy(t *testing.T) {
	emptyAfterBrace := "protocol bgp P {\n  neighbor 10.0.0.2 as 65001;\n  ipv4 {\n  } /* end */;\n}\n"
	emptyBraceInComment := "protocol bgp P {\n  neighbor 10.0.0.2 as 65001;\n  ipv4 {\n  } /*\n  }\n*/;\n}\n"
	runRefusalCases(t, []refusalCase{
		{"where filter", birdConf(channelOf("import where net.len < 25;")), importNone("P"), policyFormReason},
		{"commented where filter", birdConf(channelOf("import /* old */ where net.len < 25;")), importNone("P"), policyFormReason},
		{"two policy statements", birdConf(channelOf("import all; import filter F;")), importNone("P"), duplicateReason},
		{"inline filter", birdConf(channelOf("import filter { accept; };")), importNone("P"), "an inline filter has no equivalent in birdy's policy model"},
		{"unicast block twice", birdConf(channelOf("import all; };\n  ipv4 { import none;")), importNone("P"), duplicateReason},
		{"empty block, comment after the brace", birdConf(emptyAfterBrace), exportNone("P"), commentReason},
		{"empty block, brace inside the comment", birdConf(emptyBraceInComment), exportNone("P"), commentReason},
		{"inherited export in survives a local export all", birdConf(effectivePolicyConfig), exportNone("OWN_ALL"), policyFormReason},
		{"inherited where would be overridden by a new statement", birdConf(effectivePolicyConfig), exportNone("INHERITS_WHERE"), policyFormReason},
		{"unresolved template chain", birdConf(effectivePolicyConfig), importNone("CHAINED"), templateChainText},
	})
}

func TestApplyDraftPeerChannel_RefusesWhenAnIncludeMayHideThePolicy(t *testing.T) {
	files := map[string]string{
		"bird.conf": "include \"templates.conf\";\ninclude \"peers.conf\";\n",
		"templates.conf": `template bgp T_INC {
  include "template-tail.conf";
}

template bgp T_PREFIX {
  ipv4 {
    export in 10.0.0.0/8 all;
    include "prefix-tail.conf";
  };
}

template bgp T_INC_FIRST {
  ipv4 {
    include "first-tail.conf";
    export all;
  };
}

template bgp T_PLAIN_INC {
  ipv4 {
    include "plain-tail.conf";
  };
}
`,
		"template-tail.conf": "ipv4 { import where net.len < 25; };\n",
		"prefix-tail.conf":   "export where net.len < 25;\n",
		"first-tail.conf":    "export where net.len < 25;\n",
		"plain-tail.conf":    "export where net.len < 25;\n",
		"channel-tail.conf":  "import where net.len < 25;\n",
		"peer-tail.conf":     "ipv4 { export all; };\n",
		"peers.conf": `protocol bgp CHANNEL_INC {
  neighbor 10.0.0.2 as 65001;
  ipv4 {
    include "channel-tail.conf";
  };
}

protocol bgp PEER_INC {
  neighbor 10.0.0.3 as 65001;
  include "peer-tail.conf";
  ipv4 { import all; };
}

protocol bgp TEMPLATE_INC from T_INC {
  neighbor 10.0.0.4 as 65001;
  ipv4 { export all; };
}

protocol bgp WITH_PREFIX from T_PREFIX {
  neighbor 10.0.0.5 as 65001;
  ipv4 { export all; };
}

protocol bgp WITHOUT_PREFIX from T_PLAIN_INC {
  neighbor 10.0.0.6 as 65001;
  ipv4 { export all; };
}

protocol bgp INC_BEFORE_EXPORT from T_INC_FIRST {
  neighbor 10.0.0.7 as 65001;
  ipv4 { export all; };
}
`,
	}
	tests := []struct {
		peer, direction string
	}{
		{"CHANNEL_INC", "import"}, {"PEER_INC", "import"}, {"TEMPLATE_INC", "import"},
		{"WITH_PREFIX", "export"}, {"WITHOUT_PREFIX", "export"}, {"INC_BEFORE_EXPORT", "export"},
	}
	for _, test := range tests {
		t.Run(test.peer, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, files)
			var session configmap.BGPSession
			for _, peer := range configmap.ProjectConfig(parsed).Peers {
				if peer.Name == test.peer {
					session = peer
				}
			}
			if got := session.Channels[0].PolicyBlockFor(test.direction).Issue; got != configmap.PolicyIssueIncluded {
				t.Errorf("projected %s issue = %d, want PolicyIssueIncluded", test.direction, got)
			}
			changed := importNone(test.peer)
			if test.direction == "export" {
				changed = exportNone(test.peer)
			}

			assertRefused(t, parsed, changed, includeReason)

			// A plain-number limit would drop an action the include may state.
			assertRefused(t, parsed, importLimit(test.peer), includeReason)
		})
	}
	t.Run("a peer on a template without an include stays editable", func(t *testing.T) {
		files["peers.conf"] += "\nprotocol bgp PLAIN from T_CLEAN {\n  neighbor 10.0.0.8 as 65001;\n}\n"
		files["templates.conf"] += "\ntemplate bgp T_CLEAN {\n  ipv4 { import all; };\n}\n"
		parsed, root := parseConfigFiles(t, files)

		if got := applyDraft(t, parsed, root, exportNone("PLAIN"))["peers.conf"]; !strings.Contains(got, "export none;") {
			t.Errorf("export none draft wrote nothing:\n%s", got)
		}
		if got := applyDraft(t, parsed, root, importLimit("PLAIN"))["peers.conf"]; !strings.Contains(got, "import limit 5;") {
			t.Errorf("import limit draft wrote no limit:\n%s", got)
		}
	})
}

func TestChannelFilterRef_CanonicalTextSpellsTheOptionForm(t *testing.T) {
	tests := []struct {
		ref  configmap.ChannelFilterRef
		want string
	}{
		{configmap.ChannelFilterRef{Mode: configmap.FilterAll}, "all"},
		{configmap.ChannelFilterRef{Mode: configmap.FilterNone}, "none"},
		{configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "F"}, "filter F"},
		{configmap.ChannelFilterRef{Mode: configmap.FilterInline}, ""},
	}
	for _, test := range tests {
		if got := test.ref.CanonicalText(); got != test.want {
			t.Errorf("CanonicalText(%+v) = %q, want %q", test.ref, got, test.want)
		}
	}
}

func TestApplyDraftPeerChannel_RefusesAnImportLimitItWouldShorten(t *testing.T) {
	const limitFormReason = "birdy reads only a plain number as an import limit; an action, off or a symbol stays as written"
	files := birdConf(`template bgp T {
  ipv4 { import limit 100 action restart; };
}

protocol bgp INHERITED from T {
  neighbor 10.0.0.2 as 65001;
}

protocol bgp OFF {
  neighbor 10.0.0.3 as 65001;
  ipv4 { import limit off; };
}

protocol bgp TWICE {
  neighbor 10.0.0.4 as 65001;
  ipv4 { import limit 5; import limit 6; };
}
`)
	runRefusalCases(t, []refusalCase{
		{name: "an action inherited from the template", files: files, draft: importLimit("INHERITED"), reason: limitFormReason},
		{name: "off in the channel", files: files, draft: importLimit("OFF"), reason: limitFormReason},
		{name: "the limit set twice", files: files, draft: importLimit("TWICE"), reason: duplicateReason},
	})
}

const removableOverrideConfig = `template bgp T {
  local as 1;
  ipv4 { import all; };
}

protocol bgp EXTERNAL from T {
  neighbor 10.0.0.2 as 65001;
  ipv4 {
    import none;
    export all;
    import limit 50;
  };
}

protocol bgp INTERNAL from T {
  neighbor 10.0.0.3 as 1;
  ipv4 {
    export all;
  };
}
`

func TestApplyDraftPeerChannel_RemovesOnlyTheNamedOwnStatements(t *testing.T) {
	runWriteCases(t, []writeCase{
		{
			name: "a policy the template states again and a limit", files: birdConf(removableOverrideConfig),
			draft: channelDraftFor("EXTERNAL", configmap.ChannelDraft{Family: "ipv4", RemoveImport: true, RemoveImportLimit: true}),
			want:  birdConf(with(removableOverrideConfig, "    import none;\n    export all;\n    import limit 50;\n", "    export all;\n")),
		},
		{
			name: "an iBGP policy no template states", files: birdConf(removableOverrideConfig),
			draft: channelDraftFor("INTERNAL", configmap.ChannelDraft{Family: "ipv4", RemoveExport: true}),
			want:  birdConf(with(removableOverrideConfig, "as 1;\n  ipv4 {\n    export all;\n  };", "as 1;\n  ipv4 {\n  };")),
		},
	})
}

func TestApplyDraftPeerChannel_RefusesARemovalBIRDWouldRejectOrCannotMean(t *testing.T) {
	files := birdConf(removableOverrideConfig)
	runRefusalCases(t, []refusalCase{
		{
			name: "an eBGP export no template states", files: files,
			draft:  channelDraftFor("EXTERNAL", configmap.ChannelDraft{Family: "ipv4", RemoveExport: true}),
			reason: "removing this statement leaves an eBGP channel without an explicit policy, which BIRD 3 rejects, and the template states none",
		},
		{
			name: "an option the channel does not state itself", files: files,
			draft:  channelDraftFor("INTERNAL", configmap.ChannelDraft{Family: "ipv4", RemoveImport: true}),
			reason: "the channel states no such option itself, so there is nothing to remove",
		},
		{
			name: "removing and setting one option", files: files,
			draft:  channelDraftFor("EXTERNAL", configmap.ChannelDraft{Family: "ipv4", RemoveImport: true, Import: filterNone}),
			reason: "the draft removes and sets the same channel option",
		},
	})
}

// The body states the channel each filter was rendered for. The names say nothing,
// and the second filter's marker names no direction at all.
const markedFilterConfig = `filter imp_CUSTOMER_v4 {
  # birdy-channel: ipv4 import
  accept;
}

filter exp_CUSTOMER_v6 {
  # birdy-channel: ipv6 export
  accept;
}

filter unreadable_marker {
  # birdy-channel: ipv4
  accept;
}

filter raw_v6 { accept; }

protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 { import none; export all; };
  ipv6 { import all; export none; };
}
`

func namedFilter(name string) *configmap.ChannelFilterRef {
	return &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: name}
}

func TestApplyDraftPeerChannel_TrustsTheBodyMarkerOverTheFilterName(t *testing.T) {
	runWriteCases(t, []writeCase{
		{
			name: "the channel the filter states", files: birdConf(markedFilterConfig),
			draft: channelDraftFor("P", configmap.ChannelDraft{Family: "ipv4", Import: namedFilter("imp_CUSTOMER_v4")}),
			want:  birdConf(with(markedFilterConfig, "ipv4 { import none;", "ipv4 { import filter imp_CUSTOMER_v4;")),
		},
		{
			name: "a filter that states no channel", files: birdConf(markedFilterConfig),
			draft: channelDraftFor("P", configmap.ChannelDraft{Family: "ipv6", Export: namedFilter("raw_v6")}),
			want:  birdConf(with(markedFilterConfig, "ipv6 { import all; export none; };", "ipv6 { import all; export filter raw_v6; };")),
		},
	})
	runRefusalCases(t, []refusalCase{
		{
			name: "the other family", files: birdConf(markedFilterConfig),
			draft:  channelDraftFor("P", configmap.ChannelDraft{Family: "ipv6", Export: namedFilter("imp_CUSTOMER_v4")}),
			reason: markerChannelReason,
		},
		{
			name: "the other direction", files: birdConf(markedFilterConfig),
			draft:  channelDraftFor("P", configmap.ChannelDraft{Family: "ipv4", Export: namedFilter("imp_CUSTOMER_v4")}),
			reason: markerChannelReason,
		},
		{
			name: "a marker without a readable channel", files: birdConf(markedFilterConfig),
			draft:  channelDraftFor("P", configmap.ChannelDraft{Family: "ipv4", Import: namedFilter("unreadable_marker")}),
			reason: markerUnreadableReason,
		},
	})
}

// A create may not replace a template limit birdy cannot reproduce: BIRD would apply
// the default action to the plain number it writes.
func TestApplyDraftPeerCreate_RefusesALimitTheTemplateWouldLose(t *testing.T) {
	const config = `template bgp T {
  local as 65000;
  ipv4 {
    import all;
    export none;
    import limit 5000 action warn;
  };
}

protocol device {}
`
	parsed, _ := parseConfigFiles(t, birdConf(config))
	neighbor, remoteAS, limit := "10.0.0.1", int64(65001), int64(6000)
	draft := configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "NEW", Kind: configmap.ChangeCreate, Template: "T",
		Neighbor: &neighbor, RemoteAS: &remoteAS,
		Channels: []configmap.ChannelDraft{{Family: "ipv4", ImportLimit: &limit}},
	}}}

	assertRefused(t, parsed, draft, "birdy reads only a plain number as an import limit; an action, off or a symbol stays as written")
}
