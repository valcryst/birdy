package web

import (
	"net/url"
	"strings"
	"testing"
)

const adaptivePeerConfImportLimit = `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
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
  ipv6 {
    import keep filtered;
    import limit 300;
  };
}
`

func TestAdaptivePeerImportLimitStagesOnlyAChangedNumber(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfImportLimit)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="ipv4_import_limit" name="ipv4_import_limit" class="mono" value="100"`,
		`id="ipv6_import_limit" name="ipv6_import_limit" class="mono" value="300"`,
		"BIRD&#39;s default action, disable, applies.",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_import_limit": {"0100"}, "ipv6_import_limit": {"300"},
	})
	assertNothingSaved(t, env, rec, "the unchanged limits")

	rec = postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"}, "ipv4_import_limit": {"5000"}, "ipv6_import_limit": {"400"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if len(change.Channels) != 2 || *change.Channels[0].ImportLimit != 5000 || *change.Channels[1].ImportLimit != 400 ||
		change.Channels[0].Import != nil || change.Channels[1].Export != nil {
		t.Errorf("channels = %+v, want only the two import limits", change.Channels)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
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
  ipv6 {
    import keep filtered;
    import limit 400;
  };
  ipv4 {
    import limit 5000;
  };
}
`)
	if event := newestEvent(t, env); !strings.HasSuffix(event.Message, "peer AS702_SR3_V4 ipv4 import limit 5000 ipv6 import limit 400") {
		t.Errorf("audit message = %q, want both staged limits", event.Message)
	}
}

func TestAdaptivePeerImportLimitStaysReadOnlyWhereItWouldChangeAnAction(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), strings.Replace(adaptivePeerConfImportLimit, "import limit 100;", "import limit 100 action restart;", 1))
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `name="ipv4_import_limit" class="mono" value="100 action restart" autocomplete="off" placeholder="number of routes" disabled>`; !strings.Contains(page, want) {
		t.Errorf("the form should hold %q", want)
	}
	postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "ipv4_import_limit": {"5000"}})
	assertNoPeerDraft(t, env, "a limit that names an action")

	body := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "ipv6_import_limit": {"0"}}).Body.String()
	if !strings.Contains(body, importLimitRangeProblem) {
		t.Errorf("the form should refuse a limit of 0 with %q", importLimitRangeProblem)
	}
	assertNoPeerDraft(t, env, "a limit of 0")
}

func TestAdaptiveImportLimitDraftComparesConfiguredBirdNumbers(t *testing.T) {
	if limit, problem := adaptiveImportLimitDraft("0x1388", "5000"); limit != nil || problem != "" {
		t.Errorf("draft = (%v, %q), want no change", limit, problem)
	}
}
