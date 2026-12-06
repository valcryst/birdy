package web

import (
	"strings"
	"testing"
)

// The updater refuses a local AS on an update, so the form only reads the statement,
// but the operator still has to see which AS the session uses.
func TestAdaptivePeerEditShowsTheLocalASItInherits(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `<input type="text" id="localAS" class="mono" value="65547" disabled>`; !strings.Contains(page, want) {
		t.Errorf("the form should show the local AS read-only: %s", want)
	}
	if !strings.Contains(page, "Comes from template verizon.") {
		t.Error("the local AS should name the template it comes from")
	}
}
