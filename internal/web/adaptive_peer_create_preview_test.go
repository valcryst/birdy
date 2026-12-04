package web

import (
	"net/url"
	"strings"
	"testing"
)

// postNewPeerPreview posts the create form to the pane's endpoint from a page opened
// just now, unless the test set draftView itself.
func postNewPeerPreview(t *testing.T, env *testEnv, form url.Values) previewResp {
	t.Helper()
	if _, set := form["draftView"]; !set {
		form.Set("draftView", shownDraftView(t, env, "/peers/new"))
	}
	return decodePreview(t, env.do(t, "POST", "/peers/new/preview", form).Body.String())
}

func newPeerPreviewForm() url.Values {
	return url.Values{
		"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
		"remoteAS": {"64500"}, "channel": {"ipv4"},
	}
}

// The pane shows the block a stage would write and the file it goes to, and stages
// nothing: no draft, no file, and never the password the block carries.
func TestAdaptivePeerCreatePreviewShowsTheBlockWithoutStaging(t *testing.T) {
	env := localPeerEnv(t)
	const password = "lab-secret"
	form := newPeerPreviewForm()
	form.Set("password", password)

	pr := postNewPeerPreview(t, env, form)
	if pr.Err != "" {
		t.Fatalf("a complete form should preview: err=%q", pr.Err)
	}
	if pr.File != "bgp.d/verizon.conf" {
		t.Errorf("file = %q, want the file of the template the block declares from", pr.File)
	}
	for _, want := range []string{
		"protocol bgp AS64500_LAB from verizon {",
		"  neighbor 10.77.9.2 as 64500;",
		"  password \"********\";",
		"  ipv4;",
		"}",
	} {
		if !strings.Contains(pr.Preview, want) {
			t.Errorf("preview should contain %q:\n%s", want, pr.Preview)
		}
	}
	assertMaskedSecret(t, "the preview", pr.Preview, password)
	assertNoPeerDraft(t, env, "a preview")
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
}

// The server-side field checks answer the pane too, so a half-filled form shows the
// sentence a stage would refuse it with instead of a block.
func TestAdaptivePeerCreatePreviewNamesTheRefusedField(t *testing.T) {
	env := localPeerEnv(t)
	form := newPeerPreviewForm()
	form.Set("neighbor", "10.77.9")

	pr := postNewPeerPreview(t, env, form)
	if pr.Err != "A neighbor must be a single IPv4 or IPv6 address." {
		t.Errorf("err = %q, want the neighbor refusal the form shows", pr.Err)
	}
	if pr.Preview != "" || pr.File != "" {
		t.Errorf("a refused form previewed file=%q block=%q, want neither", pr.File, pr.Preview)
	}
	assertNoPeerDraft(t, env, "a refused preview")
}

// A preview merges into the pending draft exactly as a save does, so a tab opened
// before that draft shows the refusal instead of a block no stage would store.
func TestAdaptivePeerCreatePreviewRefusesAStaleDraftView(t *testing.T) {
	env := localPeerEnv(t)
	form := newPeerPreviewForm()
	form.Set("draftView", shownDraftView(t, env, "/peers/new"))

	stage := newPeerPreviewForm()
	stage.Set("name", "AS64501_SR3_V4")
	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/new", stage), "stage a second block")

	pr := postNewPeerPreview(t, env, form)
	if !strings.Contains(pr.Err, "pending draft changed") {
		t.Errorf("err = %q, want the stale draft refusal the save gives", pr.Err)
	}
	if pr.Preview != "" {
		t.Errorf("a stale view previewed a block:\n%s", pr.Preview)
	}
}
