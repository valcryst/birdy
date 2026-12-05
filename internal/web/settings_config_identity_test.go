package web

import (
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

// The adaptive files are the source of truth; the database may still hold an
// older identity. The page must show what the config files state and leave the
// database values in their own form.
func TestAdaptiveSettingsShowsTheConfigIdentity(t *testing.T) {
	env, _ := newAdaptiveEnv(t)
	if err := env.store.SaveSettings(store.Settings{
		RouterID:       "192.0.2.1",
		LocalASN:       nullInt(64501),
		BirdSocketPath: "/run/birdy/bird.ctl",
		ListenAddr:     "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}
	writeAdaptiveFile(t, env.confPath,
		"define OWNAS = 197269;\nrouter id 10.99.0.2;\nrouter id 10.99.0.3;\ninclude \"bgp.d/*.conf\";\ncli \"/run/birdy/bird.ctl\";\n")
	writeAdaptiveFile(t, peerFile(env),
		"template bgp upstream {\n  local as OWNAS;\n}\n\nprotocol bgp AS702_SR3_V4 from upstream {\n  neighbor 10.77.3.3 as 702;\n}\n")

	page := env.do(t, "GET", "/settings?tab=general", nil).Body.String()
	for _, want := range []string{
		"From your config files",
		"197269",
		"not proven",
		"the config states more than one router id",
		`value="192.0.2.1"`,
		`value="64501"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the settings page should contain %q", want)
		}
	}
	for _, unwanted := range []string{"10.99.0.2", "10.99.0.3"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the settings page must not guess the config router id %q", unwanted)
		}
	}
}

func TestNativeSettingsDoesNotShowConfigIdentity(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveSettings(store.Settings{
		RouterID:       "192.0.2.1",
		LocalASN:       nullInt(64501),
		BirdSocketPath: "/run/birdy/bird.ctl",
		ListenAddr:     "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}

	page := env.do(t, "GET", "/settings?tab=general", nil).Body.String()
	if strings.Contains(page, "From your config files") {
		t.Error("the native settings page must not show an adaptive config identity")
	}
	if !strings.Contains(page, "The router ID and ASN open every rendered config") {
		t.Error("the native identity text should be unchanged")
	}
}
