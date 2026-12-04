package web

import (
	"net/url"
	"strings"
	"testing"
)

const adaptivePeerConfRemovableOverrides = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  ipv4 {
    import filter verizon_in;
    export none;
    import limit 100;
  };
  ipv6 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import all;
    import limit 5000;
    export all;
  };
}
`

func TestAdaptivePeerRemoveOverrideDeletesOnlyTheOwnStatements(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfRemovableOverrides)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{`name="ipv4_import_remove"`, `name="ipv4_export_remove"`, `name="ipv4_import_limit_remove"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should offer %q for a statement the channel states itself", want)
		}
	}
	for _, unwanted := range []string{`name="ipv6_import_remove"`, `name="ipv6_export_remove"`} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the form offers %q for a value only the template states", unwanted)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_import": {"all"}, "ipv4_import_remove": {"1"}, "ipv4_import_limit_remove": {"1"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	channels := onlyPeerChange(t, draft).Channels
	if len(channels) != 1 || !channels[0].RemoveImport || !channels[0].RemoveImportLimit || channels[0].RemoveExport ||
		channels[0].Import != nil || channels[0].ImportLimit != nil {
		t.Errorf("channels = %+v, want only the removal of the import and the import limit", channels)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", strings.Replace(adaptivePeerConfRemovableOverrides,
		"    import all;\n    import limit 5000;\n    export all;\n", "    export all;\n", 1))
	if event := newestEvent(t, env); !strings.HasSuffix(event.Message, "peer AS702_SR3_V4 ipv4 import removed ipv4 import limit removed") {
		t.Errorf("audit message = %q, want both removals", event.Message)
	}
}

func TestAdaptivePeerRemoveOverrideRefusesWhatLeavesNoPolicyOrAmbiguousIntent(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), strings.Replace(adaptivePeerConfRemovableOverrides, "    export none;\n    import limit 100;", "    import limit 100;", 1))
	adoptValidAdaptiveConfig(t, env)

	body := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_export_remove": {"1"},
	}).Body.String()
	if want := "removing this statement leaves an eBGP channel without an explicit policy"; !strings.Contains(body, want) {
		t.Errorf("the form should show the updater's refusal %q", want)
	}
	assertNoPeerDraft(t, env, "a removal that leaves an eBGP channel without an export policy")

	body = postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_import": {"none"}, "ipv4_import_remove": {"1"},
	}).Body.String()
	if !strings.Contains(body, removeOverrideConflict) {
		t.Errorf("the form should refuse a removal together with a value with %q", removeOverrideConflict)
	}
	assertNoPeerDraft(t, env, "a removal together with a new value")
}

func TestAdaptivePeerRemoveOverrideSurvivesALaterSaveUntilAValueReplacesIt(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfRemovableOverrides)
	adoptValidAdaptiveConfig(t, env)
	save := func(form url.Values) {
		t.Helper()
		form.Set("neighbor", "10.77.3.3")
		assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", form), "save")
	}

	save(url.Values{"ipv4_import_remove": {"1"}})
	save(url.Values{"ipv4_export": {"none"}})
	if got := onlyPeerChange(t, storedDraft(t, env)).Channels[0]; !got.RemoveImport || got.Export == nil || got.Export.CanonicalText() != "none" {
		t.Errorf("channel after the second save = %+v, want the removal kept beside the export", got)
	}

	save(url.Values{"ipv4_import": {"none"}})
	if got := onlyPeerChange(t, storedDraft(t, env)).Channels[0]; got.RemoveImport || got.Import == nil || got.Import.CanonicalText() != "none" {
		t.Errorf("channel after the third save = %+v, want the value to replace the removal", got)
	}
}
