package web

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

const newPeerFilterBlock = "protocol bgp AS64500_LAB from verizon {\n  neighbor 10.77.9.2 as 64500;\n"

func postNewPeerFilters(t *testing.T, env *testEnv, extra url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{
		"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"}, "remoteAS": {"64500"},
	}
	for key, values := range extra {
		form[key] = values
	}
	return postAdaptiveForm(t, env, "/peers/new", form)
}

// newPeerFilterTemplate states an export policy unless the channel brings one,
// because BIRD rejects an EBGP channel without it.
func newPeerFilterTemplate(channel string) string {
	if !strings.Contains(channel, "export") {
		channel += "    export none;\n"
	}
	return "protocol device {}\nfilter a_in { accept; }\nfilter b_out { accept; }\n" +
		"template bgp verizon {\n  local as 65547;\n  ipv4 {\n" + channel + "  };\n}\n"
}

func assertCreateChannels(t *testing.T, env *testEnv, want ...configmap.ChannelDraft) {
	t.Helper()
	got := onlyPeerChange(t, storedDraft(t, env)).Channels
	if len(got) != len(want) {
		t.Fatalf("channels = %+v, want %+v", got, want)
	}
	for at := range want {
		if got[at].Family != want[at].Family || refText(got[at].Import) != refText(want[at].Import) || refText(got[at].Export) != refText(want[at].Export) {
			t.Errorf("channel %d = %+v, want %+v", at, got[at], want[at])
		}
	}
}

func refText(ref *configmap.ChannelFilterRef) string {
	if ref == nil {
		return "<none>"
	}
	return ref.CanonicalText()
}

func named(name string) *configmap.ChannelFilterRef {
	return &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: name}
}

func TestAdaptivePeerCreateAFilledFilterSelectsItsChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter a_in;\n"))
	adoptValidAdaptiveConfig(t, env)

	rec := postNewPeerFilters(t, env, url.Values{
		"channel":     {"ipv6", "ipv6"},
		"ipv4_export": {" filter   b_out "},
		"ipv6_import": {"all"},
		"ipv6_export": {"none"},
	})
	assertSeeOther(t, rec, "create")

	assertCreateChannels(t, env,
		configmap.ChannelDraft{Family: "ipv4", Export: named("b_out")},
		configmap.ChannelDraft{Family: "ipv6", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterAll}, Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}})
	assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", newPeerFilterBlock+`  ipv4 {
    export filter b_out;
  };
  ipv6 {
    import all;
    export none;
  };
}`)
}

func TestAdaptivePeerCreateKeepsTheChannelWithoutAnOverride(t *testing.T) {
	cases := []struct {
		name  string
		typed url.Values
	}{
		{name: "empty fields", typed: url.Values{"channel": {"ipv4"}}},
		{name: "template filter spelled with other spacing", typed: url.Values{"ipv4_import": {"filter  a_in"}}},
		{name: "template filter on a ticked channel", typed: url.Values{"channel": {"ipv4"}, "ipv4_import": {"filter a_in"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter a_in;\n"))
			adoptValidAdaptiveConfig(t, env)

			assertSeeOther(t, postNewPeerFilters(t, env, tc.typed), "create")

			assertCreateChannels(t, env, configmap.ChannelDraft{Family: "ipv4"})
			assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", newPeerFilterBlock+"  ipv4;\n}")
		})
	}
}

func TestAdaptivePeerCreateOverridesOnlyWhatDiffersFromTheTemplate(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter a_in;\n    export none;\n"))
	adoptValidAdaptiveConfig(t, env)

	rec := postNewPeerFilters(t, env, url.Values{"ipv4_import": {"filter a_in"}, "ipv4_export": {"all"}})
	assertSeeOther(t, rec, "create")

	assertCreateChannels(t, env, configmap.ChannelDraft{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterAll}})
}

func TestAdaptivePeerCreateRefusesAFilterTheTemplateLocks(t *testing.T) {
	cases := []struct {
		name         string
		config       string
		included     string
		lockedImport bool
		lockedExport bool
	}{
		{name: "inline filter", config: newPeerFilterTemplate("    import filter { accept; };\n    export none;\n"), lockedImport: true},
		{name: "unmodeled form", config: newPeerFilterTemplate("    import where net.len > 8;\n    export none;\n"), lockedImport: true},
		{name: "duplicate statement", config: newPeerFilterTemplate("    import all;\n    import none;\n    export none;\n"), lockedImport: true},
		{name: "include in the template", config: "protocol device {}\nfilter b_out { accept; }\ntemplate bgp verizon {\n  local as 65547;\n  include \"extra.inc\";\n}\n", included: "ipv4 { import all; export none; };\n", lockedImport: true, lockedExport: true},
		{name: "unresolved chain", config: "protocol device {}\nfilter b_out { accept; }\ntemplate bgp parent_t { local as 65547; }\ntemplate bgp verizon from parent_t {\n  ipv4 { export none; };\n}\n", lockedImport: true, lockedExport: true},
	}
	for _, tc := range cases {
		for direction, locked := range map[string]bool{"import": tc.lockedImport, "export": tc.lockedExport} {
			t.Run(tc.name+" "+direction, func(t *testing.T) {
				env := localPeerEnv(t)
				writeAdaptiveFile(t, peerFile(env), tc.config)
				writeAdaptiveFile(t, filepath.Join(filepath.Dir(peerFile(env)), "extra.inc"), tc.included)
				adoptValidAdaptiveConfig(t, env)

				rec := postNewPeerFilters(t, env, url.Values{"ipv4_" + direction: {"filter b_out"}})

				if !locked {
					assertSeeOther(t, rec, "create")
					if got := onlyPeerChange(t, storedDraft(t, env)).Channels; len(got) != 1 || got[0].Family != "ipv4" {
						t.Errorf("channels = %+v, want ipv4", got)
					}
					return
				}
				page := rec.Body.String()
				if rec.Code != 200 || !strings.Contains(page, "The config updater refuses this block") {
					t.Errorf("code=%d, want the refused form", rec.Code)
				}
				if !strings.Contains(page, `<option value="filter b_out" selected>`) {
					t.Error("the refused form should keep the chosen value")
				}
				assertNoPeerDraft(t, env, "a locked "+direction)
			})
		}
	}
}

func TestAdaptivePeerCreateLockedTemplateStillTakesAnEmptyChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter { accept; };\n"))
	adoptValidAdaptiveConfig(t, env)

	assertSeeOther(t, postNewPeerFilters(t, env, url.Values{"channel": {"ipv4"}}), "create")

	assertCreateChannels(t, env, configmap.ChannelDraft{Family: "ipv4"})
}

func TestAdaptivePeerCreateChecksTheFilterWhereTheBlockIsWritten(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		peer  string
		want  bool
	}{
		{name: "filter below the template in its file", peer: "protocol device {}\ntemplate bgp verizon { local as 65547; ipv4 { export none; }; }\nfilter late_in { accept; }\n", want: true},
		{name: "filter above the include in the entry file", entry: "filter late_in { accept; }\n", peer: "protocol device {}\ntemplate bgp verizon { local as 65547; ipv4 { export none; }; }\n", want: true},
		{name: "filter below the include in the entry file", entry: "filter late_in { accept; }\n", peer: "protocol device {}\ntemplate bgp verizon { local as 65547; ipv4 { export none; }; }\n"},
		{name: "unknown filter", peer: "protocol device {}\ntemplate bgp verizon { local as 65547; ipv4 { export none; }; }\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			entry := adaptiveBirdConf
			switch tc.name {
			case "filter above the include in the entry file":
				entry = "router id 10.99.0.1;\n" + tc.entry + "include \"bgp.d/*.conf\";\n"
			case "filter below the include in the entry file":
				entry += tc.entry
			}
			writeAdaptiveFile(t, env.confPath, entry)
			writeAdaptiveFile(t, peerFile(env), tc.peer)
			adoptValidAdaptiveConfig(t, env)

			rec := postNewPeerFilters(t, env, url.Values{"ipv4_import": {"filter late_in"}})

			if tc.want {
				assertSeeOther(t, rec, "create")
				assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", "    import filter late_in;")
				return
			}
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), "The config updater refuses this block") {
				t.Errorf("code=%d, want the refused form", rec.Code)
			}
			assertNoPeerDraft(t, env, "an unresolved filter")
		})
	}
}

func TestAdaptivePeerCreateRefusesAMalformedFilter(t *testing.T) {
	env := localPeerEnv(t)

	rec := postNewPeerFilters(t, env, url.Values{"ipv4_import": {"filter"}, "ipv6_export": {"permit"}})

	page := rec.Body.String()
	if rec.Code != 200 || strings.Count(page, "Use all, none or filter NAME.") != 2 {
		t.Errorf("code=%d, want the form with an error beside both fields", rec.Code)
	}
	assertNoPeerDraft(t, env, "a malformed filter")
}

func TestPeerCreateWriterRefusesChannelsItCannotWriteSafely(t *testing.T) {
	cases := []struct {
		name  string
		draft func(*configmap.PeerDraft)
	}{
		{name: "locked template direction", draft: func(d *configmap.PeerDraft) {
			d.Channels = []configmap.ChannelDraft{{Family: "ipv4", Import: named("a_in")}}
		}},
		{name: "family twice", draft: func(d *configmap.PeerDraft) {
			d.Channels = []configmap.ChannelDraft{{Family: "ipv4"}, {Family: "ipv4"}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import where net.len > 8;\n"))
			adoptValidAdaptiveConfig(t, env)
			source, err := env.srv.readAdaptiveConfig()
			if err != nil {
				t.Fatal(err)
			}
			neighbor, remoteAS := "10.77.9.2", int64(64500)
			peer := configmap.PeerDraft{Name: "AS64500_LAB", Kind: configmap.ChangeCreate, Template: "verizon", Neighbor: &neighbor, RemoteAS: &remoteAS}
			tc.draft(&peer)

			_, blockers, err := env.srv.adaptiveEdits(source.parsed, configmap.Draft{Peers: []configmap.PeerDraft{peer}})

			if err != nil || len(blockers) == 0 {
				t.Errorf("adaptiveEdits = (%v, %v), want a blocker", blockers, err)
			}
		})
	}
}

func TestAdaptivePeerCreateNamesTheEBGPDirectionNothingStates(t *testing.T) {
	const bare = "protocol device {}\nfilter a_in { accept; }\ntemplate bgp verizon {\n  local as 65547;\n%s  ipv4 {\n%s  };\n}\n"
	cases := []struct {
		name    string
		config  string
		form    url.Values
		refused []string
	}{
		{name: "both missing", config: fmt.Sprintf(bare, "", ""), form: url.Values{"channel": {"ipv4"}}, refused: []string{"ipv4 import", "ipv4 export"}},
		{name: "one typed", config: fmt.Sprintf(bare, "", ""), form: url.Values{"ipv4_import": {"filter a_in"}}, refused: []string{"ipv4 export"}},
		{name: "family the template lacks", config: fmt.Sprintf(bare, "", "    import all;\n    export none;\n"), form: url.Values{"channel": {"ipv6"}}, refused: []string{"ipv6 import", "ipv6 export"}},
		{name: "both typed", config: fmt.Sprintf(bare, "", ""), form: url.Values{"ipv4_import": {"filter a_in"}, "ipv4_export": {"none"}}},
		{name: "opposite direction inherited", config: fmt.Sprintf(bare, "", "    export none;\n"), form: url.Values{"ipv4_import": {"all"}}},
		{name: "opposite direction inherited inline", config: fmt.Sprintf(bare, "", "    export filter { reject; };\n"), form: url.Values{"ipv4_import": {"all"}}},
		{name: "ibgp keeps its defaults", config: fmt.Sprintf(bare, "", ""), form: url.Values{"channel": {"ipv4"}, "remoteAS": {"65547"}}},
		{name: "local as is an expression", config: "define my_as = 65547;\n" + strings.Replace(fmt.Sprintf(bare, "", ""), "65547", "my_as", 1), form: url.Values{"channel": {"ipv4"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			adoptValidAdaptiveConfig(t, env)

			rec := postNewPeerFilters(t, env, tc.form)

			if len(tc.refused) == 0 {
				assertSeeOther(t, rec, "create")
				if tc.name != "local as is an expression" {
					assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", "protocol bgp AS64500_LAB from verizon")
				}
				return
			}
			page := rec.Body.String()
			if rec.Code != 200 || strings.Count(page, "rejects an eBGP channel without an explicit policy") != len(tc.refused) {
				t.Errorf("code=%d, want one blocker per missing direction %v", rec.Code, tc.refused)
			}
			for _, field := range tc.refused {
				if !strings.Contains(page, "AS64500_LAB "+field+":") {
					t.Errorf("the refusal does not name %q", field)
				}
			}
			assertNoPeerDraft(t, env, "an eBGP channel without a policy")
		})
	}
}

func TestBird3RejectsAnEBGPChannelWithoutAPolicy(t *testing.T) {
	bin := os.Getenv("BIRDY_TEST_BIRD_BINARY")
	if bin == "" {
		t.Skip("BIRDY_TEST_BIRD_BINARY names no checker")
	}
	path := filepath.Join(t.TempDir(), "bird.conf")
	config := "router id 10.99.0.1;\ntemplate bgp verizon { local as 65547; }\n" +
		"protocol bgp p from verizon { neighbor 10.77.9.2 as 64500; ipv4; }\n"
	writeAdaptiveFile(t, path, config)
	out, err := exec.Command(bin, "-p", "-c", path).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "EBGP requires explicit import policy") {
		t.Errorf("bird -p = (%v, %s), want the missing import policy refused", err, out)
	}
}

// The form follows the template select without a round trip, so the classification of
// each direction has to be right: a named filter is overridable, an inline one is not,
// and a family the template does not have must not look locked.
func TestAdaptivePeerCreateClassifiesWhatEachTemplateSupplies(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter a_in;\n    export filter { reject; };\n"))
	adoptValidAdaptiveConfig(t, env)

	states := env.srv.adaptivePeerNewForm().TemplateStates
	want := map[string]adaptiveNewPeerTemplateState{
		"verizon": {Inherit: []string{"ipv4_import"}, Locked: []string{"ipv4_export"}},
	}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("template states = %+v, want %+v", states, want)
	}
}

const adaptiveCreateMarkedFilters = `router id 10.99.0.1;
filter imp_v4 {
  # birdy-channel: ipv4 import
  accept;
}
filter out_v6 {
  # birdy-channel: ipv6 export
  accept;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func TestAdaptivePeerCreateOffersOnlyTheFiltersOfTheChannel(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveCreateMarkedFilters)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/new", nil).Body.String()
	for _, want := range []struct{ input, option string }{
		{"ipv4_import", `<option value="filter imp_v4">`},
		{"ipv6_export", `<option value="filter out_v6">`},
	} {
		if options := channelFilterSelect(t, page, want.input); !strings.Contains(options, want.option) {
			t.Errorf("the %s select should offer the filter of its channel, got %s", want.input, options)
		}
	}
	for _, unwanted := range []struct{ input, filter string }{
		{"ipv4_import", "out_v6"},
		{"ipv6_export", "imp_v4"},
	} {
		if options := channelFilterSelect(t, page, unwanted.input); strings.Contains(options, unwanted.filter) {
			t.Errorf("the %s select should hide a filter of another channel, got %s", unwanted.input, options)
		}
	}
}

// A keep-filtered statement lives inside a channel, so the box that declares the family
// has to show it. The box stays family-specific: a v6-only peer must not declare ipv4.
func TestAdaptivePeerCreateKeepFilteredDeclaresItsChannel(t *testing.T) {
	env := localPeerEnv(t)

	rec := postNewPeerFilters(t, env, url.Values{"neighbor": {"10.77.9"}, "ipv6_keep_filtered": {"1"}})

	page := rec.Body.String()
	if !strings.Contains(page, `<input type="checkbox" name="channel" value="ipv6" checked>`) {
		t.Error("keep filtered should declare the ipv6 channel")
	}
	if strings.Contains(page, `<input type="checkbox" name="channel" value="ipv4" checked>`) {
		t.Error("declaring ipv6 must leave ipv4 undeclared")
	}
}

// An import limit lives inside its channel, so typing one selects the family and the
// block states the number.
func TestAdaptivePeerCreateStagesAnImportLimit(t *testing.T) {
	env := localPeerEnv(t)

	rec := postNewPeerFilters(t, env, url.Values{"ipv4_import_limit": {"5000"}})
	assertSeeOther(t, rec, "create")

	channel := onlyPeerChange(t, storedDraft(t, env)).Channels
	if len(channel) != 1 || channel[0].Family != "ipv4" || channel[0].ImportLimit == nil || *channel[0].ImportLimit != 5000 {
		t.Errorf("channels = %+v, want the ipv4 import limit only", channel)
	}
	assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", newPeerFilterBlock+`  ipv4 {
    import limit 5000;
  };
}`)
}

// A template limit with an action stays as written: an override would drop the action,
// because BIRD applies disable when an override names none.
func TestAdaptivePeerCreateRefusesToOverrideATemplateLimitWithAnAction(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), newPeerFilterTemplate("    import filter a_in;\n    export none;\n    import limit 5000 action warn;\n"))
	adoptValidAdaptiveConfig(t, env)

	rec := postNewPeerFilters(t, env, url.Values{"ipv4_import_limit": {"6000"}})

	page := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(page, "cannot be overridden") {
		t.Errorf("code=%d, want the refused form", rec.Code)
	}
	if !strings.Contains(page, `value="6000"`) {
		t.Error("the refused form should keep the typed limit")
	}
	assertNoPeerDraft(t, env, "an overridden template limit")
}
