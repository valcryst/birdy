package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestAdaptiveBGPTemplateLifecycleStagesConfigChanges(t *testing.T) {
	env := localPeerEnv(t)
	const list = "/peers/templates"
	const name = "example_transit"
	const body = "  local as 65547;\n  ipv4 { import none; export none; };"
	assertSeeOther(t, postAdaptiveForm(t, env, list+"/new", url.Values{
		"name": {name}, "body": {body},
	}), "create")
	changes := storedDraft(t, env).Changes
	created := writtenCandidateContent(t, env, changes, "bgp.d/verizon.conf")
	if !strings.Contains(created, "template bgp example_transit {\n"+body+"\n}") {
		t.Fatalf("new template missing from candidate:\n%s", created)
	}
	writeAdaptiveFile(t, peerFile(env), created)
	clearBGPTemplateTestDraft(t, env)

	edit := list + "/" + name + "/edit"
	assertSeeOther(t, postAdaptiveForm(t, env, edit, url.Values{"body": {body + "\n  multihop 2;"}}), "edit")
	edited := writtenCandidateContent(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf")
	if !strings.Contains(edited, body+"\n  multihop 2;\n}") {
		t.Fatal("the edit did not change the template body")
	}
	writeAdaptiveFile(t, peerFile(env), edited)
	clearBGPTemplateTestDraft(t, env)

	clone := env.do(t, "GET", list+"/new?clone="+name, nil).Body.String()
	if !strings.Contains(clone, "multihop 2;") || !strings.Contains(clone, `name="clone" value="example_transit"`) {
		t.Fatal("the clone form did not load the source template")
	}
	assertSeeOther(t, postAdaptiveForm(t, env, list+"/new", url.Values{
		"name": {"example_copy"}, "clone": {name}, "body": {body + "\n  multihop 2;"},
	}), "clone")
	assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", "template bgp example_copy {\n"+body+"\n  multihop 2;\n}")
	clearBGPTemplateTestDraft(t, env)
	assertSeeOther(t, env.do(t, "POST", list+"/"+name+"/delete", url.Values{
		"draftView": {shownDraftView(t, env, list)},
	}), "delete")
	assertAdaptiveCandidateExact(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", adaptivePeerConf)
}

func clearBGPTemplateTestDraft(t *testing.T, env *testEnv) {
	t.Helper()
	if ok, err := localDrafts(t, env).Discard(storedDraft(t, env)); err != nil || !ok {
		t.Fatalf("discard staged draft: ok=%v err=%v", ok, err)
	}
}
