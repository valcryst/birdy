package configmap_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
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

const multicastFirstChanged = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 multicast {
    import all;
    export all;
  };
  ipv4 {
    import none;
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

const multicastOnlyChanged = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 multicast {
    import all;
  };
  ipv4 {
    import none;
  };
}
`

const commentedChannelConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 /* unicast */ { import all; export all; } /* end */;
}
`

const commentedChannelChanged = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 /* unicast */ { import none; export all; } /* end */;
}
`

const commentedAfterBlockConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 {
  } /* end */;
}
`

const commentedBraceConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 { import all; } /*
  }
*/;
}
`

const commentedBraceChanged = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 { import all; export none; } /*
  }
*/;
}
`

const emptyBlockBraceCommentConfig = `protocol bgp P {
  neighbor 10.0.0.2 as 65001;
  ipv4 {
  } /*
  }
*/;
}
`

func importNoneDraft() configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "P",
		Kind: configmap.ChangeUpdate,
		Channels: []configmap.ChannelDraft{{
			Family: "ipv4",
			Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone},
		}},
	}}}
}

func TestApplyDraftPeerChannel_NeverTouchesAnotherChannelVariant(t *testing.T) {
	tests := []struct {
		name, config, want string
	}{
		{"multicast block precedes the unicast block", multicastFirstConfig, multicastFirstChanged},
		{"multicast is the only block", multicastOnlyConfig, multicastOnlyChanged},
		{"comments sit between the tokens", commentedChannelConfig, commentedChannelChanged},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": test.config})

			candidate := applyDraft(t, parsed, root, importNoneDraft())

			if got := candidate["bird.conf"]; got != test.want {
				t.Errorf("config after the draft:\n%s\nwant:\n%s", got, test.want)
			}
		})
	}
}

func TestApplyDraftPeerChannel_RefusesWhatItCannotReadAsOnePolicy(t *testing.T) {
	tests := []struct {
		name, channel, reason string
	}{
		{"where filter", "import where net.len < 25;", "birdy rewrites only all, none and filter NAME; this form of the option stays as written"},
		{"commented where filter", "import /* old */ where net.len < 25;", "birdy rewrites only all, none and filter NAME; this form of the option stays as written"},
		{"two policy statements", "import all; import filter F;", "the option is set more than once in this block"},
		{"inline filter", "import filter { accept; };", "an inline filter has no equivalent in birdy's policy model"},
		{"unicast block twice", "import all; };\n  ipv4 { import none;", "the option is set more than once in this block"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := "protocol bgp P {\n  neighbor 10.0.0.2 as 65001;\n  ipv4 { " + test.channel + " };\n}\n"
			parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": config})

			edits, err := configmap.ApplyDraft(parsed, importNoneDraft())

			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) {
				t.Fatalf("ApplyDraft = %v, %v; want an UpdateError", edits, err)
			}
			assertBlockerReason(t, refusal.Blocked, test.reason)
		})
	}
}

func exportNoneDraft() configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "P",
		Kind: configmap.ChangeUpdate,
		Channels: []configmap.ChannelDraft{{
			Family: "ipv4",
			Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNone},
		}},
	}}}
}

func TestApplyDraftPeerChannel_NeverWritesIntoABraceThatSitsInAComment(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": commentedBraceConfig})

	candidate := applyDraft(t, parsed, root, exportNoneDraft())

	if got := candidate["bird.conf"]; got != commentedBraceChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, commentedBraceChanged)
	}
}

func TestApplyDraftPeerChannel_RefusesAnEmptyBlockWhoseCommentFollowsTheBrace(t *testing.T) {
	for _, config := range []string{commentedAfterBlockConfig, emptyBlockBraceCommentConfig} {
		parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": config})

		edits, err := configmap.ApplyDraft(parsed, exportNoneDraft())

		refusal := &configmap.UpdateError{}
		if !errors.As(err, &refusal) || len(edits) != 0 {
			t.Fatalf("ApplyDraft = %v, %v; want an UpdateError and no edits for\n%s", edits, err, config)
		}
		assertBlockerReason(t, refusal.Blocked, "the statement carries a comment birdy would drop")
	}
}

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

func channelDraftFor(peer string, channel configmap.ChannelDraft) configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{Name: peer, Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{channel}}}}
}

func TestApplyDraftPeerChannel_ChecksTheEffectivePolicyOfAChangedDirection(t *testing.T) {
	none := &configmap.ChannelFilterRef{Mode: configmap.FilterNone}
	limit := int64(5)
	policyReason := "birdy rewrites only all, none and filter NAME; this form of the option stays as written"
	chainReason := "the template this protocol declares from itself declares from another template, which birdy does not resolve"
	tests := []struct {
		name, peer string
		channel    configmap.ChannelDraft
		reason     string
	}{
		{"inherited export in survives a local export all", "OWN_ALL", configmap.ChannelDraft{Family: "ipv4", Export: none}, policyReason},
		{"inherited where would be overridden by a new statement", "INHERITS_WHERE", configmap.ChannelDraft{Family: "ipv4", Export: none}, policyReason},
		{"unresolved template chain", "CHAINED", configmap.ChannelDraft{Family: "ipv4", Import: none}, chainReason},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": effectivePolicyConfig})

			edits, err := configmap.ApplyDraft(parsed, channelDraftFor(test.peer, test.channel))

			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) || len(edits) != 0 {
				t.Fatalf("ApplyDraft = %v, %v; want an UpdateError and no edits", edits, err)
			}
			assertBlockerReason(t, refusal.Blocked, test.reason)
		})
	}
	allowed := []struct {
		name, peer string
		channel    configmap.ChannelDraft
	}{
		{"a clean template override", "PLAIN", configmap.ChannelDraft{Family: "ipv4", Export: none}},
		{"a local statement that masks an inherited where", "OVERRIDES_WHERE", configmap.ChannelDraft{Family: "ipv4", Export: none}},
		{"an unchanged direction beside an unresolved chain", "CHAINED", configmap.ChannelDraft{Family: "ipv4", ImportLimit: &limit}},
		{"an unchanged export beside an inherited export in", "OWN_ALL", configmap.ChannelDraft{Family: "ipv4", ImportLimit: &limit}},
	}
	for _, test := range allowed {
		t.Run(test.name, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": effectivePolicyConfig})

			if edits, err := configmap.ApplyDraft(parsed, channelDraftFor(test.peer, test.channel)); err != nil || len(edits) == 0 {
				t.Fatalf("ApplyDraft = %v, %v; want edits", edits, err)
			}
		})
	}
}

func TestApplyDraftPeerChannel_RefusesAFilterDeclaredBelowTheChange(t *testing.T) {
	forward := "protocol bgp P {\n  neighbor 10.0.0.2 as 65001;\n  ipv4 { import all; };\n}\n\nfilter F { accept; }\n"
	backward := "filter F { accept; }\n\n" + forward[:len(forward)-len("\nfilter F { accept; }\n")]
	draft := channelDraftFor("P", configmap.ChannelDraft{Family: "ipv4", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "F"}})

	parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": forward})
	edits, err := configmap.ApplyDraft(parsed, draft)
	refusal := &configmap.UpdateError{}
	if !errors.As(err, &refusal) || len(edits) != 0 {
		t.Fatalf("forward: ApplyDraft = %v, %v; want an UpdateError and no edits", edits, err)
	}
	assertBlockerReason(t, refusal.Blocked, "the filter is declared after this protocol, and BIRD resolves a filter name only above the statement that uses it")

	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": backward})
	if got := applyDraft(t, parsed, root, draft)["bird.conf"]; !strings.Contains(got, "import filter F;") {
		t.Errorf("filter above the peer: config after the draft:\n%s\nwant import filter F;", got)
	}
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

func TestApplyDraftPeerChannel_RefusesWhenAnIncludeMayHideThePolicy(t *testing.T) {
	const includeReason = "an include in this block may state or change the policy, which birdy does not read"
	none := &configmap.ChannelFilterRef{Mode: configmap.FilterNone}
	limit := int64(5)
	files := map[string]string{
		"bird.conf": `include "templates.conf";
include "peers.conf";
`,
		"templates.conf": `template bgp T_INC {
  include "template-tail.conf";
}

template bgp T_PLAIN {
  ipv4 { import all; };
}
`,
		"template-tail.conf": "ipv4 { import where net.len < 25; };\n",
		"peers.conf": `protocol bgp CHANNEL_INC {
  neighbor 10.0.0.2 as 65001;
  ipv4 {
    include "channel-policy.conf";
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

protocol bgp PLAIN from T_PLAIN {
  neighbor 10.0.0.5 as 65001;
}
`,
		"channel-policy.conf": "import where net.len < 25;\n",
		"peer-tail.conf":      "ipv4 { export all; };\n",
	}
	for _, peer := range []string{"CHANNEL_INC", "PEER_INC", "TEMPLATE_INC"} {
		t.Run(peer, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, files)
			session := peerByName(t, configmap.ProjectConfig(parsed), peer)
			if got := session.Channels[0].PolicyBlockFor("import").Issue; got != configmap.PolicyIssueIncluded {
				t.Errorf("projected import issue = %d, want PolicyIssueIncluded", got)
			}

			edits, err := configmap.ApplyDraft(parsed, channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", Import: none}))

			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) || len(edits) != 0 {
				t.Fatalf("ApplyDraft = %v, %v; want an UpdateError and no edits", edits, err)
			}
			assertBlockerReason(t, refusal.Blocked, includeReason)
		})
	}
	t.Run("a direction the draft leaves alone is not blocked", func(t *testing.T) {
		parsed, _ := parseConfigFiles(t, files)

		edits, err := configmap.ApplyDraft(parsed, channelDraftFor("CHANNEL_INC", configmap.ChannelDraft{Family: "ipv4", ImportLimit: &limit}))

		if err != nil || len(edits) == 0 {
			t.Fatalf("ApplyDraft = %v, %v; want edits", edits, err)
		}
	})
	t.Run("a peer without a nested include stays editable", func(t *testing.T) {
		parsed, _ := parseConfigFiles(t, files)

		edits, err := configmap.ApplyDraft(parsed, channelDraftFor("PLAIN", configmap.ChannelDraft{Family: "ipv4", Export: none}))

		if err != nil || len(edits) == 0 {
			t.Fatalf("ApplyDraft = %v, %v; want edits", edits, err)
		}
	})
}

func TestApplyDraftPeerChannel_TemplateChannelIncludeSurvivesALocalExport(t *testing.T) {
	const includeReason = "an include in this block may state or change the policy, which birdy does not read"
	none := &configmap.ChannelFilterRef{Mode: configmap.FilterNone}
	limit := int64(5)
	files := map[string]string{
		"bird.conf": `include "templates.conf";
include "peers.conf";
`,
		"templates.conf": `template bgp T_PREFIX {
  ipv4 {
    export in 10.0.0.0/8 all;
    include "channel-tail.conf";
  };
}

template bgp T_INC_FIRST {
  ipv4 {
    include "channel-tail-first.conf";
    export all;
  };
}

template bgp T_PLAIN_INC {
  ipv4 {
    include "channel-tail-plain.conf";
  };
}
`,
		"channel-tail.conf":       "export where net.len < 25;\n",
		"channel-tail-plain.conf": "export where net.len < 25;\n",
		"channel-tail-first.conf": "export where net.len < 25;\n",
		"peers.conf": `protocol bgp WITH_PREFIX from T_PREFIX {
  neighbor 10.0.0.2 as 65001;
  ipv4 { export all; };
}

protocol bgp INC_BEFORE_EXPORT from T_INC_FIRST {
  neighbor 10.0.0.4 as 65001;
  ipv4 { export all; };
}

protocol bgp WITHOUT_PREFIX from T_PLAIN_INC {
  neighbor 10.0.0.3 as 65001;
  ipv4 { export all; };
}
`,
	}
	for _, peer := range []string{"WITH_PREFIX", "WITHOUT_PREFIX", "INC_BEFORE_EXPORT"} {
		t.Run(peer, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, files)
			session := peerByName(t, configmap.ProjectConfig(parsed), peer)
			if got := session.Channels[0].PolicyBlockFor("export").Issue; got != configmap.PolicyIssueIncluded {
				t.Errorf("projected export issue = %d, want PolicyIssueIncluded", got)
			}

			edits, err := configmap.ApplyDraft(parsed, channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", Export: none}))

			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) || len(edits) != 0 {
				t.Fatalf("ApplyDraft = %v, %v; want an UpdateError and no edits", edits, err)
			}
			assertBlockerReason(t, refusal.Blocked, includeReason)

			edits, err = configmap.ApplyDraft(parsed, channelDraftFor(peer, configmap.ChannelDraft{Family: "ipv4", ImportLimit: &limit}))
			if err != nil || len(edits) == 0 {
				t.Fatalf("import limit: ApplyDraft = %v, %v; want edits", edits, err)
			}
		})
	}
}

func peerByName(t *testing.T, projection *configmap.Projection, name string) configmap.BGPSession {
	t.Helper()
	for _, peer := range projection.Peers {
		if peer.Name == name {
			return peer
		}
	}
	t.Fatalf("projection has no peer %s", name)
	return configmap.BGPSession{}
}
