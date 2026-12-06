package web

import (
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

const adaptivePeerConfFilterAfterPeer = `template bgp verizon {
  local as 65547;
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import all;
    export none;
  };
}

filter late_in { accept; }
`

const adaptivePeerConfOwnChannel = `filter verizon_in { accept; }
filter verizon_out { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import keep filtered;
    import filter verizon_in;
    export none;
  };
}
`

const adaptivePeerConfTwoFilters = `filter verizon_in { accept; }
filter verizon_out { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
}
`

const adaptivePeerConfInheritedInline = `template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter /* keep */ { accept; };
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
}
`

const adaptivePeerConfLocalOverInlineTemplate = `template bgp verizon {
  local as 65547;
  ipv4 {
    import filter { accept; };
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import all;
  };
}
`

const adaptivePeerConfDuplicateImport = `protocol bgp AS702_SR3_V4 {
  local as 65547;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import all;
    import none;
    export none;
  };
}
`

const adaptivePeerConfInheritedDuplicate = `template bgp verizon {
  local as 65547;
  ipv4 {
    import all;
    import none;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
}
`

const adaptivePeerConfWhereImport = `protocol bgp AS702_SR3_V4 {
  local as 65547;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import /* legacy */ where net ~ [ 10.0.0.0/8+ ];
    export none;
  };
}
`

const adaptivePeerConfTemplateChain = `filter v6_in { accept; }

template bgp transit_base {
  local as 65547;
  ipv6 {
    import filter v6_in;
    export none;
  };
}

template bgp transit from transit_base {
  multihop 2;
}

protocol bgp AS702_SR3_V6 from transit {
  neighbor 2001:db8:77::3 as 702;
  ipv6 {
    import all;
    export none;
  };
}
`

const adaptivePeerConfMulticastFirst = `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 multicast {
    import none;
    export none;
  };
  ipv4 {
    import all;
    export none;
  };
}
`

const adaptivePeerConfDualStack = `filter v6_in { accept; }

template bgp transit {
  local as 65547;
}

protocol bgp AS702_SR3_V6 from transit {
  neighbor 2001:db8:77::3 as 702;
  ipv4 {
    import all;
    export none;
  };
  ipv6 {
    import all;
    export none;
  };
}
`

func TestAdaptivePeerChannelFilterSaveOfTheInheritedValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`<select id="ipv4_import" name="ipv4_import"`,
		`<select id="ipv4_export" name="ipv4_export"`,
		`<summary class="inherited-policy">Inherited by template verizon: <span class="mono">filter verizon_in</span> (click to override)</summary>`,
		`<summary class="inherited-policy">Inherited by template verizon: <span class="mono">none</span> (click to override)</summary>`,
		`<option value="" selected>Use template verizon</option>`,
		"Comes from template verizon",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_import": {""}, "ipv4_export": {""},
	})
	assertNothingSaved(t, env, rec, "an unchanged inherited import filter")
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
}

func TestAdaptivePeerChannelFilterOverridesAnInheritedChannel(t *testing.T) {
	env := localPeerEnv(t)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.3"},
		"ipv4_import": {"none"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if len(change.Channels) != 1 || change.Channels[0].Family != "ipv4" ||
		change.Channels[0].Import == nil || change.Channels[0].Import.Mode != configmap.FilterNone ||
		change.Channels[0].Export != nil || change.Channels[0].ImportLimit != nil {
		t.Errorf("channels = %+v, want only the ipv4 import none", change.Channels)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import none;
  };
}
`)
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4 ipv4 import none" {
		t.Errorf("audit message = %q, want the staged channel option", event.Message)
	}
}

// A form save rewrites only the channel direction it was given: the statements
// beside it and the other channel variant keep their bytes.
func TestAdaptivePeerChannelFilterEditsOnlyTheGivenDirection(t *testing.T) {
	tests := []struct {
		name, config, want string
		form               url.Values
	}{
		{
			name:   "options beside the changed import stay",
			config: adaptivePeerConfOwnChannel,
			form:   url.Values{"neighbor": {"10.77.3.3"}, "ipv4_import": {"all"}, "ipv4_export": {"filter verizon_out"}},
			want: `filter verizon_in { accept; }
filter verizon_out { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import keep filtered;
    import all;
    export filter verizon_out;
  };
}
`,
		},
		{
			name:   "the multicast variant is left alone",
			config: adaptivePeerConfMulticastFirst,
			form:   url.Values{"neighbor": {"10.77.3.3"}, "ipv4_import": {"filter verizon_in"}},
			want: `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 multicast {
    import none;
    export none;
  };
  ipv4 {
    import filter verizon_in;
    export none;
  };
}
`,
		},
		{
			name:   "a local statement over an inline template filter",
			config: adaptivePeerConfLocalOverInlineTemplate,
			form:   url.Values{"neighbor": {"10.77.3.3"}, "ipv4_import": {"none"}},
			want: `template bgp verizon {
  local as 65547;
  ipv4 {
    import filter { accept; };
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import none;
  };
}
`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), test.config)
			adoptValidAdaptiveConfig(t, env)

			rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", test.form)

			assertSeeOther(t, rec, "save")
			assertAdaptiveCandidateExact(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", test.want)
			assertPeerFileUnchanged(t, env, test.config)
		})
	}
}

func TestAdaptivePeerChannelFilterRefusesUnknownFilterWithTheUpdaterBlocker(t *testing.T) {
	env := localPeerEnv(t)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.3"},
		"ipv4_export": {"filter nowhere"},
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "The config updater refuses this change") {
		t.Fatalf("code=%d, want the form with the updater's refusal", rec.Code)
	}
	assertNoPeerDraft(t, env, "an undeclared filter name")
}

func TestAdaptivePeerChannelFilterRefusesAFilterDeclaredAfterThePeer(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfFilterAfterPeer)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if strings.Contains(page, `<option value="filter late_in"`) {
		t.Error("an undeclared-at-use filter must not appear in the dropdown")
	}
	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.3"},
		"ipv4_import": {"filter late_in"},
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "the filter is declared after this protocol") {
		t.Fatalf("code=%d, want the form with the declared-after refusal", rec.Code)
	}
	assertNoPeerDraft(t, env, "a filter declared after the peer")
	assertPeerFileUnchanged(t, env, adaptivePeerConfFilterAfterPeer)
}

type lockedChannelCase struct {
	name, config, peer, neighbor, family, hint string
	// origin names the template a locked direction inherits from, when it does.
	origin      string
	checkStaged bool
}

var lockedChannelCases = []lockedChannelCase{
	{name: "inherited inline with comment", config: adaptivePeerConfInheritedInline, family: "ipv4", hint: "an inline filter has no equivalent", origin: "Inherited by template verizon", checkStaged: true},
	{name: "duplicate local", config: adaptivePeerConfDuplicateImport, family: "ipv4", hint: "the option is set more than once"},
	{name: "duplicate inherited", config: adaptivePeerConfInheritedDuplicate, family: "ipv4", hint: "the option is set more than once"},
	{name: "where with comment", config: adaptivePeerConfWhereImport, family: "ipv4", hint: "birdy rewrites only all, none and filter NAME"},
	{name: "unresolved template inheritance", config: adaptivePeerConfTemplateChain, peer: "AS702_SR3_V6",
		neighbor: "2001:db8:77::3", family: "ipv6", hint: "template inheritance is not resolved", checkStaged: true},
}

func TestAdaptivePeerChannelFilterStaysLockedWhenTheFilesAreAmbiguous(t *testing.T) {
	for _, tc := range lockedChannelCases {
		if tc.peer == "" {
			tc.peer, tc.neighbor = "AS702_SR3_V4", "10.77.3.3"
		}
		t.Run(tc.name, func(t *testing.T) { assertChannelFilterLocked(t, tc, false) })
		if tc.checkStaged {
			t.Run(tc.name+" with an active draft", func(t *testing.T) { assertChannelFilterLocked(t, tc, true) })
		}
	}
}

func assertChannelFilterLocked(t *testing.T, tc lockedChannelCase, staged bool) {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), tc.config)
	adoptValidAdaptiveConfig(t, env)
	stagedChannels := []configmap.ChannelDraft{{Family: tc.family, Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}}}
	if staged {
		saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
			Name: tc.peer, Kind: configmap.ChangeUpdate, Channels: stagedChannels,
		}}})
	}

	input := tc.family + "_import"
	page := env.do(t, "GET", "/peers/"+tc.peer+"/edit", nil).Body.String()
	field := regexp.MustCompile(`<input[^>]*id="` + input + `"[^>]*>`).FindString(page)
	if !strings.Contains(field, " disabled>") || strings.Contains(field, `value="none"`) {
		t.Errorf("input = %q, want it disabled and showing the files' value", field)
	}
	if !strings.Contains(page, tc.hint) {
		t.Errorf("the form should say %q", tc.hint)
	}
	// A staged change hides the inherited state in the view, so the badge only holds
	// while the files' value is the one the field shows.
	if tc.origin != "" && !staged {
		start := strings.Index(page, `<label for="`+input+`">`)
		end := strings.Index(page[start:], "<input")
		if start < 0 || end < 0 || !strings.Contains(page[start:start+end], tc.origin) {
			t.Errorf("the locked field should name its origin %q", tc.origin)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/"+tc.peer+"/edit", url.Values{"neighbor": {tc.neighbor}, input: {"all"}})
	assertSeeOther(t, rec, "save")
	if flash := flashOf(rec); !strings.Contains(flash, "changed nothing") {
		t.Errorf("flash = %q, want the nothing-saved message", flash)
	}
	if !staged {
		assertNoPeerDraft(t, env, "a locked channel option")
	} else if draft := storedDraft(t, env); draft.Revision != 1 ||
		!reflect.DeepEqual(onlyPeerChange(t, draft).Channels, stagedChannels) {
		t.Errorf("draft = revision %d %+v, want the staged draft untouched", draft.Revision, draft.Changes.Peers)
	}
	assertPeerFileUnchanged(t, env, tc.config)
}

func TestAdaptivePeerChannelFilterEditsTheIPv6ChannelAndLeavesIPv4Alone(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfDualStack)
	adoptValidAdaptiveConfig(t, env)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V6/edit", url.Values{
		"neighbor":    {"2001:db8:77::3"},
		"ipv4_import": {"all"},
		"ipv4_export": {"none"},
		"ipv6_import": {"filter v6_in"},
		"ipv6_export": {"none"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	if got := onlyPeerChange(t, draft).Channels; len(got) != 1 || got[0].Family != "ipv6" ||
		got[0].Import == nil || got[0].Import.Name != "v6_in" || got[0].Export != nil {
		t.Errorf("channels = %+v, want only the ipv6 import filter v6_in", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", `filter v6_in { accept; }

template bgp transit {
  local as 65547;
}

protocol bgp AS702_SR3_V6 from transit {
  neighbor 2001:db8:77::3 as 702;
  ipv4 {
    import all;
    export none;
  };
  ipv6 {
    import filter v6_in;
    export none;
  };
}
`)
}

func TestAdaptivePeerChannelFilterGreysOutTheOptionsOfADisabledChannel(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`<select id="ipv4_import" name="ipv4_import" class="mono">`,
		`<select id="ipv4_export" name="ipv4_export" class="mono">`,
		`<select id="ipv6_import" name="ipv6_import" class="mono" disabled>`,
		`<select id="ipv6_export" name="ipv6_export" class="mono" disabled>`,
		"The ipv6 channel is disabled",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}
}

func TestAdaptivePeerChannelFilterIgnoresADisabledChannelsOptionsInARequest(t *testing.T) {
	env := localPeerEnv(t)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.4"},
		"ipv6_import": {"all"},
	})
	assertSeeOther(t, rec, "save")
	if got := onlyPeerChange(t, storedDraft(t, env)).Channels; len(got) != 0 {
		t.Errorf("channels = %+v, want no change for the disabled ipv6 channel", got)
	}
}

func TestAdaptivePeerChannelFilterGreysOutAChannelTheDraftDisables(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfDualStack)
	adoptValidAdaptiveConfig(t, env)
	off := false
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V6", Kind: configmap.ChangeUpdate,
		Channels: []configmap.ChannelDraft{{Family: "ipv6", Present: &off}},
	}}})

	page := env.do(t, "GET", "/peers/AS702_SR3_V6/edit", nil).Body.String()
	for _, want := range []string{
		`<select id="ipv4_import" name="ipv4_import" class="mono">`,
		`<select id="ipv6_import" name="ipv6_import" class="mono" disabled>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}
}

func TestAdaptivePeerChannelFilterShowsOnlyAFreshDraft(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfTwoFilters)
	adoptValidAdaptiveConfig(t, env)
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate,
		Channels: []configmap.ChannelDraft{{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "verizon_out"}}},
	}}})

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `<option value="filter verizon_out" selected>`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.3"},
		"ipv4_import": {"all"},
		"ipv4_export": {"filter verizon_out"},
	})
	assertSeeOther(t, rec, "save")
	channel := onlyPeerChange(t, storedDraft(t, env)).Channels
	if len(channel) != 1 || channel[0].Import == nil || channel[0].Import.Mode != configmap.FilterAll ||
		channel[0].Export == nil || channel[0].Export.Name != "verizon_out" {
		t.Errorf("channels = %+v, want the new import and the staged export", channel)
	}
}

func TestAdaptivePeerChannelFilterIgnoresAStaleDraft(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfTwoFilters)
	adoptValidAdaptiveConfig(t, env)
	if _, err := localDrafts(t, env).SaveDraft(configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate,
		Channels: []configmap.ChannelDraft{{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "verizon_out"}}},
	}}}, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `<summary class="inherited-policy">Inherited by template verizon: <span class="mono">none</span> (click to override)</summary>`; !strings.Contains(page, want) {
		t.Errorf("the form should show the files' export, want %q", want)
	}
	if strings.Contains(page, `<option value="filter verizon_out" selected>`) {
		t.Error("the stale draft reached the form")
	}
}

func TestAdaptiveChannelFilterDraftReadsOnlyTheThreeShapes(t *testing.T) {
	cases := []struct {
		shown, typed string
		want         *configmap.ChannelFilterRef
		problem      bool
	}{
		{typed: ""},
		{shown: "all", typed: " all "},
		{shown: "filter a", typed: "filter  a"},
		{shown: "all", typed: "none", want: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}},
		{typed: "all", want: &configmap.ChannelFilterRef{Mode: configmap.FilterAll}},
		{typed: "filter A_out", want: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "A_out"}},
		{typed: "filter", problem: true},
		{typed: "filter a b", problem: true},
		{typed: "accept", problem: true},
	}
	for _, tc := range cases {
		got, problem := adaptiveChannelFilterDraft(tc.shown, tc.typed)
		if !reflect.DeepEqual(got, tc.want) || (problem != "") != tc.problem {
			t.Errorf("draft(%q, %q) = %+v, %q; want %+v, problem=%v", tc.shown, tc.typed, got, problem, tc.want, tc.problem)
		}
	}
}

// The filter is read before the include, so every peer may reference it. Its body
// states the channel; the name is what a bug would read instead.
const adaptiveEntryMarkedFilter = `router id 10.99.0.1;
filter imp_TRANSIT_v4 {
  # birdy-channel: ipv4 import
  accept;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func channelFilterSelect(t *testing.T, page, input string) string {
	t.Helper()
	open := strings.Index(page, `<select id="`+input+`"`)
	if open < 0 {
		t.Fatalf("the page renders no select for %s", input)
	}
	closeAt := strings.Index(page[open:], "</select>")
	if closeAt < 0 {
		t.Fatalf("the select for %s is not closed", input)
	}
	return page[open : open+closeAt]
}

func TestAdaptivePeerChannelFilterOffersOnlyTheFiltersOfItsOwnChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveEntryMarkedFilter)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfDualStack)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V6/edit", nil).Body.String()
	if options := channelFilterSelect(t, page, "ipv4_import"); !strings.Contains(options, `<option value="filter imp_TRANSIT_v4">`) {
		t.Errorf("the ipv4 import select should offer the filter of its channel, got %s", options)
	}
	for _, input := range []string{"ipv6_import", "ipv4_export", "ipv6_export"} {
		if options := channelFilterSelect(t, page, input); strings.Contains(options, "imp_TRANSIT_v4") {
			t.Errorf("the %s select should hide a filter of another channel, got %s", input, options)
		}
	}
	if options := channelFilterSelect(t, page, "ipv6_export"); !strings.Contains(options, `<option value="filter v6_in">`) {
		t.Errorf("a filter that states no channel stays offered, got %s", options)
	}
}

func TestAdaptivePeerChannelFilterRefusesAFilterOfAnotherChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveEntryMarkedFilter)
	adoptValidAdaptiveConfig(t, env)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor":    {"10.77.3.3"},
		"ipv4_export": {"filter imp_TRANSIT_v4"},
	})

	if page := rec.Body.String(); rec.Code != 200 || !strings.Contains(page, "The filter belongs to the ipv4 import channel.") {
		t.Errorf("code=%d, want the form with the refusal beside the field", rec.Code)
	}
	assertNoPeerDraft(t, env, "a filter of another channel")
}

func TestAdaptivePeerCreateRefusesAFilterOfAnotherChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveEntryMarkedFilter)
	adoptValidAdaptiveConfig(t, env)

	rec := postNewPeerFilters(t, env, url.Values{"ipv4_export": {"filter imp_TRANSIT_v4"}})

	if page := rec.Body.String(); rec.Code != 200 || !strings.Contains(page, "The filter belongs to the ipv4 import channel.") {
		t.Errorf("code=%d, want the form with the refusal beside the field", rec.Code)
	}
	assertNoPeerDraft(t, env, "a filter of another channel")
}
