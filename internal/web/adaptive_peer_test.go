package web

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerConfInherited puts the neighbor statement into the template, which
// is the shape a draft cannot rewrite: it would have to copy the address into the
// peer and drop the inheritance.
const adaptivePeerConfInherited = `template bgp verizon {
  local as 197269;
  multihop 2;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import filter verizon_in;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
}

filter verizon_in { accept; }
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

// peerFile is the file of the fixture config that declares the peer.
func peerFile(env *testEnv) string {
	return filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
}

// adaptivePeerConfWithPassword is the fixture config with a password on the peer
// itself, the shape a password change rewrites in place.
const adaptivePeerConfWithPassword = `template bgp verizon {
  local as 197269;
  multihop 2;
  ipv4 {
    import filter verizon_in;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  password "old-secret";
}

filter verizon_in { accept; }
`

// adaptivePeerConfKeys is the fixture config with TCP-AO keys, the form a password
// must not be written beside.
const adaptivePeerConfKeys = `protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.3 as 702;
  keys { key { id 1; secret "ao-secret"; }; };
}
`

const adaptivePeerConfBareMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop;
}
`

// The template's multihop must not show for a peer that states direct.
const adaptivePeerConfDirect = `template bgp verizon {
  local as 197269;
  multihop 2;
  ipv4 {
    import filter verizon_in;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  direct;
}

filter verizon_in { accept; }
`

// Saving 2 for 0x2 must be recognized as the same hop count.
const adaptivePeerConfHexMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop 0x2;
}
`

func TestAdaptivePeersListShowsPeersFromTheConfigFiles(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers", nil).Body.String()
	for _, want := range []string{
		"Peers in your config files",
		"AS702_SR3_V4",
		"10.77.3.3",
		"10.77.3.1",
		"from verizon",
		"local as 197269",
		"read-only",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the peers page should contain %q", want)
		}
	}
	if strings.Contains(page, "No peers configured yet") {
		t.Error("adaptive mode rendered the empty model table")
	}
	if rec := env.do(t, "GET", "/peers/NO_SUCH_PEER/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("editing a peer the files do not declare: code=%d, want 404", rec.Code)
	}
}

// TestAdaptivePeerPasswordSaveStagesADraftWithoutEchoingIt covers the local password
// change: the stored secret never reaches the page, and the draft carries just the
// password because the neighbor field was not changed.
func TestAdaptivePeerPasswordSaveStagesADraftWithoutEchoingIt(t *testing.T) {
	env := localPeerEnv(t)
	const newPassword = "s3cret-transit"
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptAdaptiveConfig(t, env)

	if page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String(); strings.Contains(page, "old-secret") {
		t.Fatal("the edit form echoed the stored password")
	}
	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"password": {newPassword},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}

	draft, ok, err := localDrafts(t, env).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	change := draft.Changes.Peers[0]
	if change.Kind != configmap.ChangeUpdate || change.Password == nil || *change.Password != newPassword {
		t.Errorf("peer change = %+v, want an update carrying the new password", change)
	}
	if change.Neighbor != nil {
		t.Error("an unchanged neighbor must not be written back by a password save")
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConfWithPassword; got != want {
		t.Error("saving a draft wrote a config file")
	}
	if flash := flashOf(rec); !strings.Contains(flash, "draft revision 1") || strings.Contains(flash, newPassword) {
		t.Errorf("flash = %q, want the stored revision and no password", flash)
	}
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4" {
		t.Errorf("audit message = %q, want the peer and revision only", event.Message)
	}
	if page := env.do(t, "GET", "/changes", nil).Body.String(); strings.Contains(page, newPassword) ||
		!strings.Contains(page, "password &#34;********&#34;") {
		t.Error("the changes page should show the masked password and no value")
	}
}

// TestAdaptivePeerSaveKeepsAStagedPassword covers the field merge: saving another
// field of the same peer keeps the password the draft already stages.
func TestAdaptivePeerSaveKeepsAStagedPassword(t *testing.T) {
	env := localPeerEnv(t)
	drafts := localDrafts(t, env)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	staged := "staged-secret"
	if _, err := drafts.SaveDraft(configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: &staged,
	}}}, baseline.LogicalHash); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if draft.Revision != 2 || len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft = revision %d with %d peer changes, want revision 2 with one", draft.Revision, len(draft.Changes.Peers))
	}
	change := draft.Changes.Peers[0]
	if change.Neighbor == nil || *change.Neighbor != "10.77.3.4" {
		t.Errorf("neighbor = %v, want the saved address", change.Neighbor)
	}
	if change.Password == nil || *change.Password != staged {
		t.Errorf("password = %v, want the staged %q kept", change.Password, staged)
	}
}

// TestAdaptivePeerCreateStagesANewBlockWithItsPassword covers the create path: the
// block lands in its template's file and the password reaches neither page nor audit.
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
	rec := env.do(t, "POST", "/peers/new", url.Values{
		"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
		"remoteAS": {"64500"}, "password": {newPassword}, "channel": {"ipv4"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create: code=%d body=%s", rec.Code, rec.Body.String())
	}

	draft, ok, err := localDrafts(t, env).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	change := draft.Changes.Peers[0]
	if change.Kind != configmap.ChangeCreate || change.Template != "verizon" || change.Password == nil ||
		*change.Password != newPassword {
		t.Errorf("peer change = %+v, want a create from verizon carrying the password", change)
	}
	if len(change.Channels) != 1 || change.Channels[0].Family != "ipv4" {
		t.Errorf("channels = %+v, want the one ipv4 channel the form offered", change.Channels)
	}
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", `protocol bgp AS64500_LAB from verizon {
  neighbor 10.77.9.2 as 64500;
  password "lab-secret";
  ipv4;
}`)
	if flash := flashOf(rec); strings.Contains(flash, newPassword) {
		t.Errorf("flash = %q, want no password", flash)
	}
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

	rec := env.do(t, "POST", "/peers/new", url.Values{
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
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft for a block without a template", ok, err)
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConf; got != want {
		t.Error("a refused create wrote a config file")
	}
}

// TestAdaptivePeerCreateStaysReadOnlyWithoutATemplate stops the form before the
// operator fills it: a config that declares no template bgp block leaves no block to
// stage, and an empty required select would only hide that.
func TestAdaptivePeerCreateStaysReadOnlyWithoutATemplate(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), "filter verizon_in { accept; }\n")
	adoptAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/new", nil).Body.String()
	if !strings.Contains(page, "The config declares no template bgp block") {
		t.Error("the create page should say why it cannot stage a block")
	}
	if strings.Contains(page, "Stage new peer") {
		t.Error("the form must not offer a block it cannot stage")
	}
}

// adoptAdaptiveConfig records the files on disk as the baseline, the way an operator
// adopts a config they edited by hand.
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

func assertAdaptiveCandidateFile(t *testing.T, env *testEnv, changes configmap.Draft, path string, want ...string) {
	t.Helper()
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	candidate, blockers, err := env.srv.adaptiveEdits(source.parsed, changes)
	if err != nil || len(blockers) != 0 {
		t.Fatalf("adaptiveEdits = (%v, %v), want a writable candidate", blockers, err)
	}
	for _, file := range candidate.set.Files {
		if file.Path != path {
			continue
		}
		for _, text := range want {
			if !strings.Contains(file.Content, text) {
				t.Errorf("candidate file %s:\n%s\nwant it to hold:\n%s", path, file.Content, text)
			}
		}
		return
	}
	t.Fatalf("the candidate does not write %s", path)
}

// TestAdaptivePeerPasswordSaveRefusesAnotherAuthenticationForm keeps a password out
// of a block BIRD pairs with a different authentication, and keeps every secret out
// of the refusal.
func TestAdaptivePeerPasswordSaveRefusesAnotherAuthenticationForm(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfKeys)
	adoptAdaptiveConfig(t, env)

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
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
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft beside TCP-AO keys", ok, err)
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConfKeys; got != want {
		t.Error("a refused save wrote a config file")
	}
}

// TestAdaptivePeerSaveStoresATypedPendingDraft stores a peer change as the instance's pending draft.
func TestAdaptivePeerSaveStoresATypedPendingDraft(t *testing.T) {
	env := localPeerEnv(t)
	path := peerFile(env)
	before := readAdaptiveFile(t, path)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}

	draft, ok, err := localDrafts(t, env).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if draft.Revision != 1 || !draft.Pending() {
		t.Errorf("stored draft = revision %d, pending %v; want revision 1 pending", draft.Revision, draft.Pending())
	}
	if draft.BaseHash != baseline.LogicalHash {
		t.Errorf("base hash = %q, want the logical hash of the adopted files %q", draft.BaseHash, baseline.LogicalHash)
	}
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	change := draft.Changes.Peers[0]
	if change.Name != "AS702_SR3_V4" || change.Kind != configmap.ChangeUpdate ||
		change.Neighbor == nil || *change.Neighbor != "10.77.3.4" {
		t.Errorf("peer change = %+v, want an update of AS702_SR3_V4 to 10.77.3.4", change)
	}

	if got := readAdaptiveFile(t, path); got != before {
		t.Error("saving a draft wrote a config file")
	}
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

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.4"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if page := rec.Body.String(); !strings.Contains(page, "Read-only") {
		t.Error("the page should stop the edit")
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft for files birdy does not own", ok, err)
	}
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
	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.9"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft for an inherited neighbor", ok, err)
	}
}

func TestAdaptivePeerMultihopSaveOfTheInheritedValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="2" autocomplete="off">`,
		"Comes from template verizon",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"2"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if flash := flashOf(rec); !strings.Contains(flash, "changed nothing") {
		t.Errorf("flash = %q, want the nothing-saved message", flash)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft for an unchanged inherited multihop", ok, err)
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConf; got != want {
		t.Error("saving a draft wrote a config file")
	}
}

func TestAdaptivePeerMultihopOverrideKeepsTheStagedPassword(t *testing.T) {
	env := localPeerEnv(t)
	drafts := localDrafts(t, env)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	staged := "staged-secret"
	if _, err := drafts.SaveDraft(configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: &staged,
	}}}, baseline.LogicalHash); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"3"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if draft.Revision != 2 || len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft = revision %d with %d peer changes, want revision 2 with one",
			draft.Revision, len(draft.Changes.Peers))
	}
	change := draft.Changes.Peers[0]
	if change.Multihop == nil || *change.Multihop != 3 {
		t.Errorf("multihop = %v, want the saved 3", change.Multihop)
	}
	if change.Password == nil || *change.Password != staged {
		t.Errorf("password = %v, want the staged %q kept", change.Password, staged)
	}
	if change.Neighbor != nil {
		t.Errorf("neighbor = %q, want the unchanged address left out", *change.Neighbor)
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConf; got != want {
		t.Error("saving a draft wrote a config file")
	}
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", "multihop 2;", "multihop 3;")
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: peer AS702_SR3_V4 multihop 3" {
		t.Errorf("audit message = %q, want the peer, revision and the staged number", event.Message)
	}
}

func TestAdaptivePeerMultihopShowsThePendingDraftValue(t *testing.T) {
	env := localPeerEnv(t)
	drafts := localDrafts(t, env)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	staged := int64(5)
	if _, err := drafts.SaveDraft(configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Multihop: &staged,
	}}}, baseline.LogicalHash); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="5" autocomplete="off">`,
		"Staged in the pending draft",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"5"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the pending draft", ok, err)
	}
	if draft.Revision != 1 || len(draft.Changes.Peers) != 1 || draft.Changes.Peers[0].Multihop == nil ||
		*draft.Changes.Peers[0].Multihop != 5 {
		t.Errorf("draft = revision %d with changes %+v, want revision 1 staging multihop 5",
			draft.Revision, draft.Changes.Peers)
	}
}

func TestAdaptivePeerMultihopSaveOfTheHexValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfHexMultihop)
	adoptAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `id="multihop" name="multihop" class="mono" value="0x2" autocomplete="off">`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"2"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if flash := flashOf(rec); !strings.Contains(flash, "changed nothing") {
		t.Errorf("flash = %q, want the nothing-saved message", flash)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (_, %v, %v), want no draft for an unchanged hex multihop", ok, err)
	}
	if got, want := readAdaptiveFile(t, peerFile(env)), adaptivePeerConfHexMultihop; got != want {
		t.Error("saving a draft wrote a config file")
	}
}

func TestAdaptivePeerMultihopStaysReadOnlyWhenUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		config string
		hint   string
	}{
		{name: "bare multihop", config: adaptivePeerConfBareMultihop, hint: "The multihop statement is one birdy cannot rewrite"},
		{name: "direct", config: adaptivePeerConfDirect, hint: "The session is direct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			adoptAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
			for _, want := range []string{
				tc.hint,
				`id="multihop" name="multihop" class="mono" value="" autocomplete="off" disabled>`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("the form should contain %q", want)
				}
			}

			rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
				"neighbor": {"10.77.3.3"},
				"multihop": {"4"},
			})
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
			}
			if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
				t.Errorf("CurrentDraft = (_, %v, %v), want no draft for an unsupported multihop", ok, err)
			}
			if got, want := readAdaptiveFile(t, peerFile(env)), tc.config; got != want {
				t.Error("a refused save wrote a config file")
			}
		})
	}
}

func TestAdaptivePeerSaveKeepsTheRestOfAPendingDraft(t *testing.T) {
	env := localPeerEnv(t)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	drafts := localDrafts(t, env)
	routerID := "10.99.0.2"
	if _, err := drafts.SaveDraft(configmap.Draft{RouterID: &routerID}, baseline.LogicalHash); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.5"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: code=%d body=%s", rec.Code, rec.Body.String())
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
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

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.5"}})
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
