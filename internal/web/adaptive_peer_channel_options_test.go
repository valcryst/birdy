package web

import (
	"strings"
	"testing"
)

const adaptivePeerConfChannelOptions = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  ipv4 {
    table master4;
    import filter verizon_in;
    export none;
    import limit 100 action restart;
    next hop self;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import keep filtered;
  };
  ipv6 {
    import all;
    export none;
    import limit 5000;
    export limit 50;
  };
}
`

func TestAdaptivePeerFormShowsEveryChannelOptionReadOnly(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfChannelOptions)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`<span class="mono">100 action restart</span>`,
		"birdy reads only a plain number as an import limit",
		`<span class="mono">5000</span>`,
		"BIRD&#39;s default action, disable, applies.",
		`<span class="mono">master4</span>`,
		"birdy does not model a per-channel or import table",
		`<span class="mono">self</span>`,
		`<span class="mono">import keep filtered</span>`,
		`<span class="mono">export limit 50</span>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}
}
