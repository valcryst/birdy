package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerConfInherited puts the neighbor statement into the template, which
// is the shape a draft cannot rewrite: it would have to copy the address into the
// peer and drop the inheritance.
const adaptivePeerConfInherited = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  multihop 2;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
}
`

// localPeerEnv is newAdaptiveEnv with the store-backed draft source New wires by
// default. The apply tests hand the runtime a read-only double, and both halves
// of the flow have to be one source or a saved draft never reaches /changes.
func localPeerEnv(t *testing.T) *testEnv {
	t.Helper()
	env, _ := newAdaptiveEnv(t)
	env.srv.drafts = localDrafts(t, env)
	return env
}

func TestNewWiresTheLocalDraftSource(t *testing.T) {
	env := newTestEnv(t, false)
	if _, ok := env.srv.drafts.(*configdraft.InstanceDrafts); !ok {
		t.Fatalf("drafts = %T, want the store-backed source New wires by default", env.srv.drafts)
	}
}

func peerFile(env *testEnv) string {
	return filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
}

const adaptivePeerConfWithPassword = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  password "old-secret";
}
`

// A password must not be written beside TCP-AO keys.
const adaptivePeerConfKeys = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import none;
    export none;
  };
  keys { key { id 1; secret "ao-secret"; }; };
  authentication ao;
}
`

const adaptivePeerConfWithoutTemplate = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import none;
    export none;
  };
}
`

func TestAdaptivePeersListShowsPeersFromTheConfigFiles(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers", nil).Body.String()
	for _, want := range []string{
		"Peers in your config files",
		"AS702_SR3_V4",
		"10.77.3.3",
		`<span class="chip">AS702</span>`,
		`<span class="chip chip-primary">ipv4</span>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the peers page should contain %q", want)
		}
	}
	// The statements and where each comes from moved to the edit page.
	for _, unwanted := range []string{
		"from verizon", "from NAME", "bird.conf:", "verizon.conf:",
		"<th>Statements</th>", "<th>Not in birdy's model</th>", "local as 197269",
	} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the peers page should not contain %q", unwanted)
		}
	}
	if strings.Contains(page, "No peers configured yet") {
		t.Error("adaptive mode rendered the empty model table")
	}
	if rec := env.do(t, "GET", "/peers/NO_SUCH_PEER/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("editing a peer the files do not declare: code=%d, want 404", rec.Code)
	}
}

func TestAdaptivePeerPasswordSaveStagesADraftWithoutEchoingIt(t *testing.T) {
	env := localPeerEnv(t)
	const newPassword = "s3cret-transit"
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptValidAdaptiveConfig(t, env)

	if page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String(); strings.Contains(page, "old-secret") {
		t.Fatal("the edit form echoed the stored password")
	}
	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"password": {newPassword},
	})
	assertSeeOther(t, rec, "save")

	change := onlyPeerChange(t, storedDraft(t, env))
	if change.Kind != configmap.ChangeUpdate {
		t.Errorf("peer change = %+v, want an update", change)
	}
	assertStagedPassword(t, change, newPassword)
	if change.Neighbor != nil {
		t.Error("an unchanged neighbor must not be written back by a password save")
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConfWithPassword)
	if flash := flashOf(rec); !strings.Contains(flash, "draft revision 1") {
		t.Errorf("flash = %q, want the stored revision", flash)
	}
	assertMaskedSecret(t, "flash", flashOf(rec), newPassword)
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4" {
		t.Errorf("audit message = %q, want the peer and revision only", event.Message)
	}
	if page := env.do(t, "GET", "/changes", nil).Body.String(); strings.Contains(page, newPassword) ||
		!strings.Contains(page, "password &#34;********&#34;") {
		t.Error("the changes page should show the masked password and no value")
	}
}

func TestAdaptivePeerSaveKeepsAStagedPassword(t *testing.T) {
	env := localPeerEnv(t)
	staged := "staged-secret"
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: &staged,
	}}})

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	assertDraftRevision(t, draft, 2)
	change := onlyPeerChange(t, draft)
	if change.Neighbor == nil || *change.Neighbor != "10.77.3.4" {
		t.Errorf("neighbor = %v, want the saved address", change.Neighbor)
	}
	assertStagedPassword(t, change, staged)
}

func TestAdaptivePeerCreateStagesANewBlockWithItsPassword(t *testing.T) {
	env := localPeerEnv(t)
	const newPassword = "lab-secret"
	// The form the operator submits has to offer the template the block declares
	// from, and no way to stage a block that declares from none.
	page := env.do(t, "GET", "/peers/new", nil).Body.String()
	if !strings.Contains(page, `<option value="verizon"`) {
		t.Fatal("the create form should offer the config's templates")
	}
	if strings.Contains(page, `<option value="">`) {
		t.Fatal("the create form must not offer a block without a template")
	}
	rec := postAdaptiveForm(t, env, "/peers/new", url.Values{
		"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
		"remoteAS": {"64500"}, "password": {newPassword}, "channel": {"ipv4"},
	})
	assertSeeOther(t, rec, "create")

	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if change.Kind != configmap.ChangeCreate || change.Template != "verizon" {
		t.Errorf("peer change = %+v, want a create from verizon", change)
	}
	assertStagedPassword(t, change, newPassword)
	if len(change.Channels) != 1 || change.Channels[0].Family != "ipv4" {
		t.Errorf("channels = %+v, want the one ipv4 channel the form offered", change.Channels)
	}
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", `protocol bgp AS64500_LAB from verizon {
  neighbor 10.77.9.2 as 64500;
  password "lab-secret";
  ipv4;
}`)
	assertMaskedSecret(t, "flash", flashOf(rec), newPassword)
	if event := newestEvent(t, env); strings.Contains(event.Message, newPassword) {
		t.Errorf("audit message = %q, want no password", event.Message)
	}
	if page := env.do(t, "GET", "/changes", nil).Body.String(); strings.Contains(page, newPassword) {
		t.Error("the changes page should not show the new password")
	}
}

// TestAdaptivePeerCreateRefusesABlockWithoutATemplate keeps the standalone block out
// of the draft: without a template the block would state no local as, which BIRD 3
// rejects and the updater cannot write. The refused page repeats what was typed,
// except the password.
func TestAdaptivePeerCreateRefusesABlockWithoutATemplate(t *testing.T) {
	env := localPeerEnv(t)

	rec := postAdaptiveForm(t, env, "/peers/new", url.Values{
		"name": {"AS64500_LAB"}, "neighbor": {"10.77.9.2"}, "remoteAS": {"64500"},
		"password": {"lab-secret"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create: code=%d body=%s", rec.Code, rec.Body.String())
	}
	page := rec.Body.String()
	for _, want := range []string{
		"A new peer needs a template bgp block to declare from.",
		`value="AS64500_LAB"`,
		`value="10.77.9.2"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the refused create should contain %q", want)
		}
	}
	if strings.Contains(page, "lab-secret") {
		t.Error("the refused create echoed the password")
	}
	assertNoPeerDraft(t, env, "a create without a template")
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
}

// TestAdaptivePeerCreateStaysReadOnlyWithoutATemplate stops the form before the
// operator fills it: a config that declares no template bgp block leaves no block to
// stage, and an empty required select would only hide that.
func TestAdaptivePeerCreateStaysReadOnlyWithoutATemplate(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithoutTemplate)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/new", nil).Body.String()
	if !strings.Contains(page, "The config declares no template bgp block") {
		t.Error("the create page should say why it cannot stage a block")
	}
	if strings.Contains(page, "Stage new peer") {
		t.Error("the form must not offer a block it cannot stage")
	}
}

func adoptAdaptiveConfig(t *testing.T, env *testEnv) {
	t.Helper()
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if err := env.store.AdoptConfigBaseline(baseline); err != nil {
		t.Fatalf("adopt baseline: %v", err)
	}
	if err := env.store.SetAppliedConfigHash(baseline.LogicalHash); err != nil {
		t.Fatalf("set applied hash: %v", err)
	}
}

// adoptValidAdaptiveConfig adopts the files and, when BIRDY_TEST_BIRD_BINARY names a
// checker, first requires that BIRD parses them. Without it the parse check is skipped.
func adoptValidAdaptiveConfig(t *testing.T, env *testEnv) {
	t.Helper()
	assertBirdParses(t, env.confPath)
	adoptAdaptiveConfig(t, env)
}

func adoptedLogicalHash(t *testing.T, env *testEnv) string {
	t.Helper()
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	return baseline.LogicalHash
}

func storedDraft(t *testing.T, env *testEnv) configdraft.Draft {
	t.Helper()
	draft, ok, err := localDrafts(t, env).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	return draft
}

func onlyPeerChange(t *testing.T, draft configdraft.Draft) configmap.PeerDraft {
	t.Helper()
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	return draft.Changes.Peers[0]
}

func assertDraftRevision(t *testing.T, draft configdraft.Draft, revision int64) {
	t.Helper()
	if draft.Revision != revision {
		t.Fatalf("draft revision = %d, want %d", draft.Revision, revision)
	}
}

func assertStagedPassword(t *testing.T, change configmap.PeerDraft, want string) {
	t.Helper()
	if change.Password == nil || *change.Password != want {
		t.Errorf("password = %v, want the staged %q", change.Password != nil, want)
	}
}

func assertPeerFileUnchanged(t *testing.T, env *testEnv, want string) {
	t.Helper()
	if got := readAdaptiveFile(t, peerFile(env)); got != want {
		t.Error("the save wrote a config file")
	}
}

func assertSeeOther(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("%s: code=%d body=%s", what, rec.Code, rec.Body.String())
	}
}

// writtenCandidateContent builds the candidate the writer makes of changes and returns
// the content of one file. With BIRDY_TEST_BIRD_BINARY set, the whole candidate must
// also pass bird -p, so a fixture or an edit BIRD would reject fails here.
func writtenCandidateContent(t *testing.T, env *testEnv, changes configmap.Draft, path string) string {
	t.Helper()
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	candidate, blockers, err := env.srv.adaptiveEdits(source.parsed, changes)
	if err != nil || len(blockers) != 0 {
		t.Fatalf("adaptiveEdits = (%v, %v), want a writable candidate", blockers, err)
	}
	dir := t.TempDir()
	content, found := "", false
	for _, file := range candidate.set.Files {
		writeAdaptiveFile(t, filepath.Join(dir, filepath.FromSlash(file.Path)), file.Content)
		if file.Path == path {
			content, found = file.Content, true
		}
	}
	if !found {
		t.Fatalf("the candidate does not write %s", path)
	}
	assertBirdParses(t, filepath.Join(dir, filepath.Base(env.confPath)))
	return content
}

func assertAdaptiveCandidateFile(t *testing.T, env *testEnv, changes configmap.Draft, path string, want ...string) {
	t.Helper()
	content := writtenCandidateContent(t, env, changes, path)
	for _, text := range want {
		if !strings.Contains(content, text) {
			t.Errorf("candidate file %s:\n%s\nwant it to hold:\n%s", path, content, text)
		}
	}
}

func assertAdaptiveCandidateExact(t *testing.T, env *testEnv, changes configmap.Draft, path, want string) {
	t.Helper()
	if got := writtenCandidateContent(t, env, changes, path); got != want {
		t.Errorf("candidate file %s:\n%s\nwant:\n%s", path, got, want)
	}
}

// assertBirdParses runs bird -p over the entry file when BIRDY_TEST_BIRD_BINARY
// names a checker, the variable the render integration tests use.
func assertBirdParses(t *testing.T, entry string) {
	t.Helper()
	bin := os.Getenv("BIRDY_TEST_BIRD_BINARY")
	if bin == "" {
		return
	}
	if out, err := exec.Command(bin, "-p", "-c", entry).CombinedOutput(); err != nil {
		t.Fatalf("bird -p rejected %s: %v\n%s", filepath.Base(entry), err, out)
	}
}

func TestAdaptivePeerPasswordSaveRefusesAnotherAuthenticationForm(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfKeys)
	adoptValidAdaptiveConfig(t, env)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"password": {"md5-secret"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	page := rec.Body.String()
	if !strings.Contains(page, "TCP-AO keys") {
		t.Error("the form should name the authentication form that refuses the password")
	}
	for _, secret := range []string{"md5-secret", "ao-secret"} {
		if strings.Contains(page, secret) {
			t.Errorf("the refused save echoed %q", secret)
		}
	}
	assertNoPeerDraft(t, env, "a password beside TCP-AO keys")
	assertPeerFileUnchanged(t, env, adaptivePeerConfKeys)
}

func TestAdaptivePeerSaveStoresATypedPendingDraft(t *testing.T) {
	env := localPeerEnv(t)
	before := readAdaptiveFile(t, peerFile(env))
	baseHash := adoptedLogicalHash(t, env)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	assertSeeOther(t, rec, "save")

	draft := storedDraft(t, env)
	if draft.Revision != 1 || !draft.Pending() {
		t.Errorf("stored draft = revision %d, pending %v; want revision 1 pending", draft.Revision, draft.Pending())
	}
	if draft.BaseHash != baseHash {
		t.Errorf("base hash = %q, want the logical hash of the adopted files %q", draft.BaseHash, baseHash)
	}
	if change := onlyPeerChange(t, draft); change.Kind != configmap.ChangeUpdate {
		t.Errorf("peer change = %+v, want an update", change)
	}
	assertStagedNeighborDraft(t, env, "10.77.3.4")

	assertPeerFileUnchanged(t, env, before)
	peers, err := env.store.ListPeers()
	if err != nil {
		t.Fatalf("list peers: %v", err)
	}
	if len(peers) != 0 {
		t.Errorf("saving a draft wrote %d model rows, want none", len(peers))
	}

	// The apply path reads the source New wired, so the stored change is what the
	// operator sees under Changes.
	if page := env.do(t, "GET", "/changes", nil).Body.String(); !strings.Contains(page, "10.77.3.4") {
		t.Error("the changes page does not show the stored draft")
	}
}

func TestAdaptivePeerSaveRefusesFilesChangedOutsideBirdy(t *testing.T) {
	env := localPeerEnv(t)
	path := peerFile(env)
	writeAdaptiveFile(t, path, readAdaptiveFile(t, path)+"\n# edited outside birdy\n")

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if page := rec.Body.String(); !strings.Contains(page, "Read-only") {
		t.Error("the page should stop the edit")
	}
	assertNoPeerDraft(t, env, "a save against files birdy does not own")
}

func TestAdaptivePeerEditRefusesAnInheritedNeighbor(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfInherited)
	adoptAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if !strings.Contains(page, "Comes from template verizon") {
		t.Error("the form should say the address comes from the template")
	}
	// The disabled input posts nothing, so a hand-built request cannot copy the
	// template's address into the peer either.
	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.9"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoPeerDraft(t, env, "an inherited neighbor")
}

func TestAdaptivePeerSaveKeepsTheRestOfAPendingDraft(t *testing.T) {
	env := localPeerEnv(t)
	routerID := "10.99.0.2"
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{RouterID: &routerID})

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.5"}})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	if draft.Revision != 2 {
		t.Errorf("revision = %d, want 2", draft.Revision)
	}
	if draft.Changes.RouterID == nil || *draft.Changes.RouterID != routerID {
		t.Error("saving a peer dropped the pending router id change")
	}
	if len(draft.Changes.Peers) != 1 || draft.Changes.Peers[0].Neighbor == nil ||
		*draft.Changes.Peers[0].Neighbor != "10.77.3.5" {
		t.Errorf("peer changes = %+v, want exactly the saved one", draft.Changes.Peers)
	}
}

func TestAdaptivePeerSaveRefusesADraftWrittenAgainstOtherFiles(t *testing.T) {
	env := localPeerEnv(t)
	drafts := localDrafts(t, env)
	routerID := "10.99.0.2"
	if _, err := drafts.SaveDraft(configmap.Draft{RouterID: &routerID}, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.5"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if page := rec.Body.String(); !strings.Contains(page, "other config files") {
		t.Error("the page should say the pending draft describes other files")
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the pending draft untouched", ok, err)
	}
	if draft.Revision != 1 || len(draft.Changes.Peers) != 0 {
		t.Errorf("stored draft = revision %d with %d peer changes, want it untouched",
			draft.Revision, len(draft.Changes.Peers))
	}
}

func TestNativePeersPageKeepsTheModelTable(t *testing.T) {
	env := newTestEnv(t, false)
	page := env.do(t, "GET", "/peers", nil).Body.String()
	if !strings.Contains(page, "Configured peers") {
		t.Error("native mode should keep the model table")
	}
	if strings.Contains(page, "Peers in your config files") {
		t.Error("native mode rendered the adaptive table")
	}
}

func TestMergePeerChangeKeepsChannelOptionsTheNewUpdateLeavesUnset(t *testing.T) {
	limit := int64(500)
	staged := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{
		{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"}, ImportLimit: &limit},
		{Family: "ipv6", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v6_out"}},
	}}
	change := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{
		{Family: "ipv4", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_in"}},
	}}
	want := []configmap.ChannelDraft{
		{
			Family:      "ipv4",
			Import:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_in"},
			Export:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"},
			ImportLimit: &limit,
		},
		staged.Channels[1],
	}

	got := mergePeerChange(staged, change).Channels

	if !reflect.DeepEqual(got, want) {
		t.Errorf("channels = %+v, want %+v", got, want)
	}
}

func TestMergePeerChangeLetsAnExplicitChannelChangeWinIncludingFilterNone(t *testing.T) {
	oldLimit, newLimit := int64(500), int64(100)
	staged := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{{
		Family:      "ipv4",
		Import:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_in"},
		Export:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"},
		ImportLimit: &oldLimit,
	}}}
	change := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{{
		Family:      "ipv4",
		Import:      &configmap.ChannelFilterRef{Mode: configmap.FilterNone},
		Export:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out_new"},
		ImportLimit: &newLimit,
	}}}

	got := mergePeerChange(staged, change).Channels

	if !reflect.DeepEqual(got, change.Channels) {
		t.Errorf("channels = %+v, want the explicit change %+v", got, change.Channels)
	}
}

func TestMergePeerChangeAppendsAChannelFamilyTheDraftDoesNotHold(t *testing.T) {
	staged := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{
		{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"}},
	}}
	change := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{
		{Family: "ipv6", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}},
	}}
	want := []configmap.ChannelDraft{staged.Channels[0], change.Channels[0]}

	got := mergePeerChange(staged, change).Channels

	if !reflect.DeepEqual(got, want) {
		t.Errorf("channels = %+v, want the staged ipv4 followed by the new ipv6 %+v", got, want)
	}
}

func TestMergePeerChangeLeavesTheStagedDraftUntouched(t *testing.T) {
	limit := int64(500)
	staged := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{{
		Family:      "ipv4",
		Export:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"},
		ImportLimit: &limit,
	}}}
	change := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{
		{Family: "ipv4", Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}},
		{Family: "ipv6", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNone}},
	}}
	stagedBefore := configmap.PeerDraft{Name: "AS702", Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{{
		Family:      "ipv4",
		Export:      &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "v4_out"},
		ImportLimit: new(int64(500)),
	}}}

	mergePeerChange(staged, change)

	if !reflect.DeepEqual(staged, stagedBefore) {
		t.Errorf("staged = %+v, want it unchanged %+v", staged, stagedBefore)
	}
}
