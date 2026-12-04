package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

// adaptiveSessionEnv adopts conf as the peer file and has the last poll read the
// peer's session, which is what the actions and the command require.
func adaptiveSessionEnv(t *testing.T, conf string) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), conf)
	adoptValidAdaptiveConfig(t, env)
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "AS702_SR3_V4", Proto: "BGP", State: "up", Since: "2026-12-04", Info: "Established"})
	env.srv.poller.Run(cancelledCtx())
	return env
}

// adaptivePeerConfInheritanceChain keeps the peer's template one level away from
// the file, which birdy flags as unsolved inheritance while BIRD still parses it.
const adaptivePeerConfInheritanceChain = `filter verizon_in { accept; }

template bgp base {
  multihop 2;
}

template bgp verizon from base {
  local as 197269;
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

func TestAdaptivePeerSessionActionsSwitchBothDirections(t *testing.T) {
	for _, tc := range []struct {
		name      string
		action    string
		enabled   bool
		confirmDo string
		warning   string
		past      string
		effect    string
		already   string
	}{
		{
			name: "disable", action: "disable", enabled: false,
			confirmDo: "peer-session-disable",
			warning:   "BIRD shuts the BGP session immediately",
			past:      "Disabled AS702_SR3_V4 in BIRD",
			effect:    "is shut now",
			already:   "already disabled",
		},
		{
			name: "enable", action: "enable", enabled: true,
			confirmDo: "peer-session-enable",
			warning:   "BIRD starts the BGP session immediately",
			past:      "Enabled AS702_SR3_V4 in BIRD",
			effect:    "starts now",
			already:   "already enabled",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := adaptiveSessionEnv(t, adaptivePeerConf)

			page := env.do(t, "GET", "/peers", nil).Body.String()
			for _, want := range []string{
				"do=peer-session-disable",
				"do=peer-session-enable",
				`data-post="/peers/AS702_SR3_V4/disable"`,
				`data-post="/peers/AS702_SR3_V4/enable"`,
				`data-confirm="Disable AS702_SR3_V4 in BIRD now?`,
				`data-confirm="Enable AS702_SR3_V4 in BIRD now?`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("the row should offer %q for a session the poll read", want)
				}
			}

			// The warning is its own page and the command is a POST: a GET must never
			// switch a session.
			confirm := env.do(t, "GET", "/confirm?do="+tc.confirmDo+"&target=AS702_SR3_V4", nil)
			if body := confirm.Body.String(); confirm.Code != http.StatusOK ||
				!strings.Contains(body, tc.warning) ||
				!strings.Contains(body, "reconfigure or restart puts the session back") ||
				!strings.Contains(body, `action="/peers/AS702_SR3_V4/`+tc.action+`"`) {
				t.Fatalf("confirm page: code=%d body=%s", confirm.Code, body)
			}
			if rec := env.do(t, "GET", "/peers/AS702_SR3_V4/"+tc.action, nil); rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("GET on the lever: code=%d, want 405", rec.Code)
			}
			if len(env.fc.toggles) != 0 {
				t.Fatalf("a GET sent commands: %+v", env.fc.toggles)
			}

			rec := env.do(t, "POST", "/peers/AS702_SR3_V4/"+tc.action, url.Values{})
			assertSeeOther(t, rec, tc.action)
			if want := (protocolToggle{name: "AS702_SR3_V4", enabled: tc.enabled}); len(env.fc.toggles) != 1 || env.fc.toggles[0] != want {
				t.Fatalf("toggles = %+v, want one %s of the peer's own session", env.fc.toggles, tc.action)
			}
			if flash := flashOf(rec); !strings.Contains(flash, tc.past) ||
				!strings.Contains(flash, "The session "+tc.effect) ||
				!strings.Contains(flash, "config files are unchanged") {
				t.Errorf("flash = %q, want the runtime effect and the missing persistence", flash)
			}
			if event := newestEvent(t, env); event.Kind != store.EventSessionToggle || !strings.Contains(event.Message, "AS702_SR3_V4") {
				t.Errorf("event = %+v, want a %s row naming the peer", event, store.EventSessionToggle)
			}

			// BIRD says "already ..." without an error code; the page must report
			// that rather than a switch, and leave the timeline alone.
			env.fc.toggleNoop = true
			before := newestEvent(t, env).ID
			rec = env.do(t, "POST", "/peers/AS702_SR3_V4/"+tc.action, url.Values{})
			assertSeeOther(t, rec, "no-op "+tc.action)
			if flash := flashOf(rec); !strings.Contains(flash, tc.already) {
				t.Errorf("flash = %q, want BIRD's own answer", flash)
			}
			if got := newestEvent(t, env); got.ID != before {
				t.Errorf("a no-op command wrote the event %+v", got)
			}

			assertPeerFileUnchanged(t, env, adaptivePeerConf)
			if _, ok, err := localDrafts(t, env).CurrentDraft(); ok || err != nil {
				t.Errorf("CurrentDraft = (%v, %v), want no draft: a run-time command stages nothing", ok, err)
			}
		})
	}
}

// The actions follow the session BIRD runs, not what the files declare: an
// unresolved template or the block's own disabled statement must not take one
// direction away.
func TestAdaptivePeerSessionActionsDoNotReadTheFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		conf string
	}{
		{
			name: "a block that declares disabled",
			conf: strings.Replace(adaptivePeerConf, "  source address 10.77.3.1;",
				"  source address 10.77.3.1;\n  disabled;", 1),
		},
		{name: "a template birdy cannot resolve", conf: adaptivePeerConfInheritanceChain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := adaptiveSessionEnv(t, tc.conf)
			page := env.do(t, "GET", "/peers", nil).Body.String()
			for _, want := range []string{"do=peer-session-enable", "do=peer-session-disable"} {
				if !strings.Contains(page, want) {
					t.Errorf("the row lacks %q although the poll read the session", want)
				}
			}
		})
	}
}

func TestAdaptivePeerSessionActionRefusesWhatItCannotAddress(t *testing.T) {
	// Cases that must be refused although the poll did name a BGP session of the peer.
	observePeerSession := func(t *testing.T, env *testEnv) {
		t.Helper()
		env.fc.protocols = append(env.fc.protocols,
			birdc.ProtocolSummary{Name: "AS702_SR3_V4", Proto: "BGP", State: "up", Info: "Established"})
		env.srv.poller.Run(cancelledCtx())
	}
	for _, tc := range []struct {
		name     string
		setup    func(t *testing.T, env *testEnv)
		readOnly bool
		want     string
	}{
		{
			name: "a session the last poll did not read",
			want: "is not running a BGP protocol named AS702_SR3_V4",
		},
		{
			name: "a protocol that is not the peer's BGP session",
			setup: func(t *testing.T, env *testEnv) {
				env.fc.protocols = append(env.fc.protocols,
					birdc.ProtocolSummary{Name: "AS702_SR3_V4", Proto: "device", State: "up"})
				env.srv.poller.Run(cancelledCtx())
			},
			want: "is not running a BGP protocol named AS702_SR3_V4",
		},
		{
			name:     "read-only birdy",
			setup:    observePeerSession,
			readOnly: true,
			want:     "sends no commands to BIRD",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			if tc.setup != nil {
				tc.setup(t, env)
			}
			env.srv.readOnly = tc.readOnly
			if page := env.do(t, "GET", "/peers", nil).Body.String(); strings.Contains(page, "peer-session-") {
				t.Error("the row offers a session lever the handler would refuse")
			}
			rec := env.do(t, "POST", "/peers/AS702_SR3_V4/disable", url.Values{})
			assertSeeOther(t, rec, "refused command")
			if len(env.fc.toggles) != 0 {
				t.Fatalf("a refused command still sent %+v", env.fc.toggles)
			}
			if flash := flashOf(rec); !strings.Contains(flash, tc.want) {
				t.Errorf("flash = %q, want one carrying %q", flash, tc.want)
			}
		})
	}
}
