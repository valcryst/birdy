package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// adaptiveBirdConf is a hand-written config the way an operator keeps one: an entry
// file with a wildcard include and a control socket, and a peer file of its own.
const adaptiveBirdConf = `router id 10.99.0.1;
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func localDrafts(t *testing.T, env *testEnv) *configdraft.InstanceDrafts {
	t.Helper()
	drafts, err := configdraft.NewInstanceDrafts(env.store, localDraftInstance)
	if err != nil {
		t.Fatalf("NewInstanceDrafts: %v", err)
	}
	return drafts
}

const adaptivePeerConf = `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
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

// adaptiveClient is the fakeClient plus the BIRD 3 write contract, so the adaptive
// gates can run without a socket.
type adaptiveClient struct {
	*fakeClient
	configPath string
	armed      bool
}

func (c *adaptiveClient) Mode() birdc.Mode { return birdc.Mode3 }

func (c *adaptiveClient) Status(context.Context) (birdc.Status, error) {
	return birdc.Status{Version: "3.3.4"}, nil
}

func (c *adaptiveClient) DaemonConfigPath(context.Context) (string, error) {
	return c.configPath, nil
}

// ReconfigureArmed answers from armed, which a test flips to model BIRD's timer
// having fired (false) or the apply still being revertible (true).
func (c *adaptiveClient) ReconfigureArmed(context.Context) (bool, error) { return c.armed, nil }

// fakeBird3Binary is a stand-in for `bird` that answers both checks birdy runs: the
// BIRD 3 version query and a successful `-p`.
func fakeBird3Binary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'BIRD version 3.3.4'; exit 0; fi\necho 'Configuration OK'\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// newAdaptiveEnv writes a hand-written config, switches to adaptive mode and wires a
// BIRD 3 client, so an apply writes the operator's own files. No baseline is
// adopted: an adaptive apply reads the files it writes and keeps that read in its
// pending payload. New wires the local draft row itself; the source returned here
// reads and writes the same row.
func newAdaptiveEnv(t *testing.T) (*testEnv, *configdraft.InstanceDrafts) {
	t.Helper()
	env := newTestEnv(t, false, func(c *Config) {
		c.BirdBinary = fakeBird3Binary(t)
		c.Client = &adaptiveClient{fakeClient: c.Client.(*fakeClient), configPath: c.BirdConfPath}
	})
	dir := filepath.Dir(env.confPath)
	writeAdaptiveFile(t, env.confPath, adaptiveBirdConf)
	writeAdaptiveFile(t, filepath.Join(dir, "bgp.d", "verizon.conf"), adaptivePeerConf)
	if err := env.store.SaveSettings(store.Settings{
		RouterID: "10.99.0.1", LocalASN: nullInt(65547),
		BirdSocketPath: "/run/birdy/bird.ctl", ListenAddr: "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}
	setAdaptiveMode(t, env)
	env.fc.calls = nil
	return env, localDrafts(t, env)
}

// setAdaptiveMode stores the mode the fixture runs in without recording a baseline.
// Adoption is not what makes the files writable; the apply's own read is.
func setAdaptiveMode(t *testing.T, env *testEnv) {
	t.Helper()
	sabotageDB(t, env, "UPDATE settings SET config_mode = 'adaptive' WHERE id = 1")
}

// recordStoredBaseline writes the settings row an adaptive version from before the
// pending payload carried its own baseline compared against.
func recordStoredBaseline(t *testing.T, env *testEnv, baseline store.ConfigBaseline) {
	t.Helper()
	raw, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	sabotageDBArgs(t, env, "UPDATE settings SET config_baseline = ? WHERE id = 1", string(raw))
}

// setAdaptiveArmed models whether BIRD still holds the pending config armed.
func setAdaptiveArmed(t *testing.T, env *testEnv, armed bool) {
	t.Helper()
	client, ok := env.srv.client.(*adaptiveClient)
	if !ok {
		t.Fatalf("test client is %T, want *adaptiveClient", env.srv.client)
	}
	client.armed = armed
}

func writeAdaptiveFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

func readAdaptiveFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// neighborDraft is the sr3 acceptance change: one neighbor of one peer.
func neighborDraft(address string) configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Neighbor: &address,
	}}}
}

// saveTestDraft stores changes the way the peer editor does: authored against the
// files as they stand on disk.
func saveTestDraft(t *testing.T, env *testEnv, drafts *configdraft.InstanceDrafts, changes configmap.Draft) configdraft.Draft {
	t.Helper()
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("read the config files: %v", err)
	}
	saved, err := drafts.SaveDraft(changes, source.current.LogicalHash)
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	return saved
}

// The preview of the local adaptive flow: the draft shows up as a diff attributed to
// the one file that holds the peer, and the page names the mode it runs in.
func TestAdaptivePeerFlowPreview(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "Adaptive") {
		t.Error("the changes page should say which config mode it is in")
	}
	if !strings.Contains(page, "10.77.3.4") || !strings.Contains(page, "bgp.d/verizon.conf") {
		t.Error("the preview should show the new neighbor in its source file")
	}
	if got := strings.Count(page, `class="file-flag"`); got != 1 {
		t.Errorf("the diff should attribute the change to exactly one file, got %d", got)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("a preview must not talk to BIRD, calls=%v", env.fc.calls)
	}
}

// Apply and confirm end to end: the candidate is armed, the confirmed files stay on
// disk while pending, and confirm writes the candidate again and advances the
// baseline.
func TestAdaptivePeerFlowApplyConfirm(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	confirmed := readAdaptiveFile(t, peerPath)

	if rec := env.do(t, "POST", "/apply", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("apply: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveApplyArmed(t, env, peerPath, confirmed)
	assertAdaptiveDraftApplied(t, env, drafts, saved.Revision)

	// The draft is applied, but the page still shows the config BIRD is running and
	// the operator is deciding to keep.
	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "10.77.3.4") || !strings.Contains(page, "waiting for you to confirm") {
		t.Error("the changes page should keep showing the armed candidate while the draft is applied")
	}

	if rec := env.do(t, "POST", "/apply/confirm", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveConfirmAdvanced(t, env, peerPath)
	if _, ok, err := drafts.CurrentDraft(); err != nil || ok {
		t.Fatalf("CurrentDraft after confirm = (_, %v, %v), want the confirmed draft consumed", ok, err)
	}
}

// assertAdaptiveDraftApplied checks that the apply claimed exactly the stored
// revision and recorded it with the candidate hash the version carries.
func assertAdaptiveDraftApplied(t *testing.T, env *testEnv, drafts *configdraft.InstanceDrafts, revision int64) {
	t.Helper()
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the applied draft", ok, err)
	}
	if current.State != store.AdaptiveDraftApplied || current.Revision != revision || current.TargetHash == "" {
		t.Fatalf("draft = revision %d state %q target %q, want revision %d applied with its target hash",
			current.Revision, current.State, current.TargetHash, revision)
	}
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	if pending.SHA256 != current.TargetHash {
		t.Errorf("pending hash = %q, want the applied draft target %q", pending.SHA256, current.TargetHash)
	}
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		t.Fatalf("decode pending payload: %v", err)
	}
	if payload.DraftInstance != localDraftInstance || payload.DraftRevision != revision ||
		payload.DraftTargetHash != current.TargetHash {
		t.Errorf("pending draft reference = %q revision %d target %q, want %q revision %d target %q",
			payload.DraftInstance, payload.DraftRevision, payload.DraftTargetHash,
			localDraftInstance, revision, current.TargetHash)
	}
	if payload.ConfirmedBaseline == nil {
		t.Error("the pending payload should carry the file set the apply read")
	}
}

// assertAdaptiveApplyArmed checks the armed window of an adaptive apply: BIRD was
// asked to check and arm, the confirmed files are back on disk, and the pending row
// holds the candidate and its mode.
func assertAdaptiveApplyArmed(t *testing.T, env *testEnv, peerPath, confirmed string) {
	t.Helper()
	if got := strings.Join(env.fc.calls, ","); got != "check,timeout" {
		t.Fatalf("configure call sequence = %q, want check,timeout", got)
	}
	if got := readAdaptiveFile(t, peerPath); got != confirmed {
		t.Error("the confirmed file must be back on disk while the apply is pending")
	}
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	if pending.Mode != store.ConfigModeAdaptive || pending.FileFormat != store.ConfigFileFormatSource {
		t.Errorf("pending version records mode %q format %q", pending.Mode, pending.FileFormat)
	}
	if !strings.Contains(pending.ConfigText, "neighbor 10.77.3.4") {
		t.Error("the pending version should hold the candidate's logical config")
	}
}

// assertAdaptiveConfirmAdvanced checks a confirmed adaptive apply: the candidate
// reached its own file, no other file changed, and the baseline moved with it.
func assertAdaptiveConfirmAdvanced(t *testing.T, env *testEnv, peerPath string) {
	t.Helper()
	if got := readAdaptiveFile(t, peerPath); !strings.Contains(got, "neighbor 10.77.3.4") {
		t.Error("confirm should write the candidate into the source file")
	}
	if !strings.Contains(readAdaptiveFile(t, env.confPath), adaptiveBirdConf) {
		t.Error("confirm must not rewrite a file the draft did not touch")
	}
	settings, _, err := env.store.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	current, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesConfigBaseline(settings.ConfigBaseline, current) {
		t.Error("confirm should advance the file baseline to the confirmed files")
	}
	versions, err := env.store.ListConfigVersions(5)
	if err != nil || len(versions) == 0 {
		t.Fatalf("history: %v %v", versions, err)
	}
	if versions[0].Status != store.ConfigConfirmed || versions[0].Mode != store.ConfigModeAdaptive {
		t.Errorf("newest version is %+v, want a confirmed adaptive apply", versions[0])
	}
}

// Files edited outside birdy are writable without adopting them: the draft is
// authored against the files as they stand, and the apply records that read in its
// pending payload instead of comparing against a stored baseline.
func TestAdaptiveApplyWritesFilesEditedOutsideBirdy(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	edited := adaptivePeerConf + "\n# hand edit\n"
	writeAdaptiveFile(t, peerPath, edited)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))

	if rec := env.do(t, "POST", "/apply", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("apply: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveApplyArmed(t, env, peerPath, edited)
	assertAdaptiveDraftApplied(t, env, drafts, saved.Revision)

	if rec := env.do(t, "POST", "/apply/confirm", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveConfirmAdvanced(t, env, peerPath)
	if got := readAdaptiveFile(t, peerPath); !strings.Contains(got, "# hand edit") ||
		!strings.Contains(got, "neighbor 10.77.3.4") {
		t.Errorf("the confirmed file should keep the hand edit and the candidate, file=%q", got)
	}
}

// Rolling back a pending adaptive apply leaves the confirmed files and the baseline
// untouched, and puts the draft back so the operator can edit it again.
func TestAdaptiveRollbackKeepsConfirmedFilesAndDraftEditable(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	before, _, err := env.store.GetSettings()
	if err != nil {
		t.Fatal(err)
	}

	env.do(t, "POST", "/apply", nil)
	setAdaptiveArmed(t, env, true)
	if rec := env.do(t, "POST", "/apply/rollback", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("rollback: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := readAdaptiveFile(t, peerPath); got != adaptivePeerConf {
		t.Error("rollback must leave the confirmed file bytes on disk")
	}
	settings, _, err := env.store.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.ConfigBaseline.LogicalHash != before.ConfigBaseline.LogicalHash {
		t.Error("rollback must not advance the file baseline")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("rollback should clear the pending apply")
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft after rollback = (_, %v, %v), want the draft back", ok, err)
	}
	if !current.Pending() || current.Revision != saved.Revision || current.TargetHash != "" {
		t.Errorf("draft after rollback = revision %d state %q target %q, want revision %d pending without a target",
			current.Revision, current.State, current.TargetHash, saved.Revision)
	}
	edited := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.5"))
	if edited.Revision != saved.Revision+1 || !edited.Pending() {
		t.Errorf("save after rollback = revision %d pending %v, want the next pending revision",
			edited.Revision, edited.Pending())
	}
}

// A draft authored against other files is not applied onto the files that stand
// now: its base hash binds it to the config it describes. The preview says so and
// offers no apply form.
func TestAdaptiveApplyRefusesADraftWrittenAgainstOtherFiles(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	if _, err := drafts.SaveDraft(neighborDraft("10.77.3.4"), strings.Repeat("a", 64)); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	before := readAdaptiveFile(t, peerPath)

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "written against other config files") {
		t.Error("the preview should refuse a draft that describes other files")
	}
	if strings.Contains(page, `action="/apply"`) {
		t.Error("a stale draft must not offer an apply form")
	}

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "written against other config files") {
		t.Errorf("the apply should refuse the stale draft, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused draft, calls=%v", env.fc.calls)
	}
	if got := readAdaptiveFile(t, peerPath); got != before {
		t.Error("a refused apply must not touch the files")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("a refused apply must not leave a pending version")
	}
}

// unclaimableDraft models a save that replaced the draft between the candidate read
// and its claim.
type unclaimableDraft struct{ *configdraft.InstanceDrafts }

func (unclaimableDraft) MarkApplied(configdraft.Draft, string) (bool, error) { return false, nil }

// The claim is a compare-and-swap on the revision: a draft that moved on stops the
// apply before any file is written.
func TestAdaptiveApplyRefusesADraftThatMovedOn(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	env.srv.drafts = unclaimableDraft{InstanceDrafts: drafts}
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	before := readAdaptiveFile(t, peerPath)

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "changed while this apply was prepared") {
		t.Errorf("the apply should refuse a draft it could not claim, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused apply, calls=%v", env.fc.calls)
	}
	if got := readAdaptiveFile(t, peerPath); got != before {
		t.Error("a refused apply must not touch the files")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("a refused apply must not leave a pending version")
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || !current.Pending() || current.Revision != saved.Revision {
		t.Errorf("draft after the refused claim = (%+v, %v, %v), want revision %d still pending",
			current, ok, err, saved.Revision)
	}
}

// An apply BIRD refuses before the version is recorded leaves the draft claimed
// with nothing to resolve it. Rendering Changes returns it to pending, so an apply
// that never happened does not lock the peer editor.
func TestAdaptiveFailedApplyReturnsTheDraftToPending(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	env.fc.cfgCheckFail = true
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	before := readAdaptiveFile(t, peerPath)

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "rolled back") {
		t.Errorf("the operator should be told the config was rolled back, flash=%q", flash)
	}
	if got := readAdaptiveFile(t, peerPath); got != before {
		t.Error("a refused apply must put the confirmed files back")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("a refused apply must not leave a pending version")
	}

	env.do(t, "GET", "/changes", nil)
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft after the failed apply = (_, %v, %v), want the draft back", ok, err)
	}
	if !current.Pending() || current.Revision != saved.Revision || current.TargetHash != "" {
		t.Errorf("draft after the failed apply = revision %d state %q target %q, want revision %d pending without a target",
			current.Revision, current.State, current.TargetHash, saved.Revision)
	}
}

// Between apply and confirm the confirmed files are the baseline. An edit made in
// that window blocks the confirm instead of writing over it.
func TestAdaptiveConfirmRefusesFileEditedWhilePending(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	env.do(t, "POST", "/apply", nil)
	env.fc.calls = nil
	edited := adaptivePeerConf + "\n# edited while pending\n"
	writeAdaptiveFile(t, peerPath, edited)

	rec := env.do(t, "POST", "/apply/confirm", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "changed outside birdy") {
		t.Errorf("confirm should refuse the drift, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("no confirm may be sent, calls=%v", env.fc.calls)
	}
	if got := readAdaptiveFile(t, peerPath); got != edited {
		t.Error("confirm must not overwrite the edit")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); !ok {
		t.Error("a refused confirm leaves the apply pending for a rollback")
	}
}

// The pending payload carries the files the apply read, so a confirm checks every
// file of that read and not just the ones the draft wrote. An edit to the entry file
// is outside the draft's write plan and must still stop the confirm.
func TestAdaptiveConfirmRefusesAnEditOutsideTheDraftWritePlan(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	env.do(t, "POST", "/apply", nil)
	env.fc.calls = nil
	edited := adaptiveBirdConf + "\n# edited while pending\n"
	writeAdaptiveFile(t, env.confPath, edited)

	rec := env.do(t, "POST", "/apply/confirm", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "cannot be confirmed") {
		t.Errorf("confirm should refuse a changed file outside the write plan, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("no confirm may be sent, calls=%v", env.fc.calls)
	}
	if got := readAdaptiveFile(t, env.confPath); got != edited {
		t.Error("confirm must not overwrite the entry file")
	}
	if got := readAdaptiveFile(t, peerPath); got != adaptivePeerConf {
		t.Error("the confirmed peer file must stay as it is")
	}
	if _, ok, _ := env.store.PendingConfigVersion(); !ok {
		t.Error("a refused confirm leaves the apply pending for a rollback")
	}
}

// The apply reads the files, runs bird -p and writes later. A file that changes in
// that window stops the write: the candidate was built from bytes that no longer
// stand on disk.
func TestAdaptiveApplyRefusesFilesChangedBetweenReadAndWrite(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	env.srv.birdBinary = birdBinaryEditingFile(t, peerPath)

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "changed before writing") {
		t.Errorf("the apply should refuse the changed files, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused apply, calls=%v", env.fc.calls)
	}
	if got := readAdaptiveFile(t, peerPath); !strings.Contains(got, "# edited during bird -p") {
		t.Errorf("the refused apply must leave the outside edit alone, file=%q", got)
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("a refused apply must not leave a pending version")
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || !current.Pending() || current.Revision != saved.Revision {
		t.Errorf("draft after the refused write = (%+v, %v, %v), want revision %d still pending",
			current, ok, err, saved.Revision)
	}
}

// birdBinaryEditingFile appends to path on every `bird -p`, so a test can edit a
// file in the window between the apply's read and its write.
func birdBinaryEditingFile(t *testing.T, path string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bird")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'BIRD version 3.3.4'; exit 0; fi\n" +
		"printf '\\n# edited during bird -p\\n' >> '" + path + "'\necho 'Configuration OK'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

// A pending payload from before applies recorded their own baseline confirms against
// the settings row its apply compared with. The row is the only base such a version
// has, so it is used when the payload carries none.
func TestAdaptiveConfirmLegacyPayloadUsesTheStoredBaseline(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	recordStoredBaseline(t, env, baseline)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	env.do(t, "POST", "/apply", nil)
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	dropConfirmedBaseline(t, env, pending)

	if rec := env.do(t, "POST", "/apply/confirm", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveConfirmAdvanced(t, env, peerPath)
}

// Adaptive mode locks the raw config editor: a block appended to a rendered config
// does not exist there, and a stored block must not sneak into the candidate.
func TestAdaptiveLocksRawConfigEditor(t *testing.T) {
	env, _ := newAdaptiveEnv(t)
	if err := env.store.SaveRawConfig("ipv4 table OLD_RAW;\n"); err != nil {
		t.Fatal(err)
	}

	rec := env.do(t, "POST", "/settings/raw", url.Values{"rawConfig": {"protocol device { };\n"}})
	if rec.Code != http.StatusForbidden {
		t.Errorf("saving the raw block in adaptive mode: code=%d, want 403", rec.Code)
	}
	settings, _, err := env.store.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.RawConfig != "ipv4 table OLD_RAW;\n" {
		t.Error("a refused raw save must leave the stored block alone")
	}
	if strings.Contains(env.do(t, "GET", "/changes", nil).Body.String(), "OLD_RAW") {
		t.Error("the raw block must not be applied to the candidate in adaptive mode")
	}

	advanced := env.do(t, "GET", "/settings?tab=advanced", nil).Body.String()
	if strings.Contains(advanced, `id="rawConfig"`) {
		t.Error("the raw editor must not be offered in adaptive mode")
	}
	if !strings.Contains(advanced, "adaptive mode") {
		t.Error("the advanced tab should say why the raw editor is locked")
	}
	if !strings.Contains(env.do(t, "GET", "/settings?tab=general", nil).Body.String(), "Config mode") {
		t.Error("the settings page should show the config mode")
	}
}

// History re-apply never crosses the mode boundary: a version rendered in native
// mode would replace the files adaptive mode manages.
func TestAdaptiveBlocksReapplyAcrossTheModeBoundary(t *testing.T) {
	env := applyReady(t)
	env.do(t, "POST", "/apply", nil)
	env.do(t, "POST", "/apply/confirm", nil)
	versions, err := env.store.ListConfigVersions(5)
	if err != nil || len(versions) == 0 {
		t.Fatalf("history: %v %v", versions, err)
	}
	native := versions[0]
	env.fc.calls = nil
	setAdaptiveMode(t, env)

	rec := env.do(t, "POST", "/changes/history/"+itoa(native.ID)+"/reapply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "applied in native mode") {
		t.Errorf("re-apply across the mode boundary should be refused, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused re-apply, calls=%v", env.fc.calls)
	}
	page := env.do(t, "GET", "/changes/history", nil).Body.String()
	if !strings.Contains(page, ">native<") {
		t.Error("the history table should show the mode a version was applied in")
	}
}

// A native apply must not be able to take the socket away, including after a mode
// switch: the raw block is the one place a rendered config can declare one.
func TestNativeApplyRefusesCandidateThatRestrictsControlSocket(t *testing.T) {
	env := applyReady(t)
	if err := env.store.SaveSettings(store.Settings{
		RouterID: "192.0.2.1", LocalASN: nullInt(65551),
		BirdSocketPath: "/run/birdy/bird.ctl", ListenAddr: "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SaveRawConfig(`cli "/run/birdy/bird.ctl" { restrict; };`); err != nil {
		t.Fatal(err)
	}

	rec := env.do(t, "POST", "/apply", nil) // nil form acknowledges risks
	if flash := flashOf(rec); !strings.Contains(flash, "cut birdy off the router") {
		t.Errorf("the apply should be refused, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused apply, calls=%v", env.fc.calls)
	}
	if _, err := os.Stat(env.confPath); !os.IsNotExist(err) {
		t.Error("bird.conf must not be written")
	}
}

// A pending adaptive apply whose timeout fired is reconciled on the next page view:
// BIRD is back on the confirmed config, the files on disk are the confirmed ones and
// the version is recorded as reverted. A restart during pending loads that state.
func TestAdaptiveReconcileRestoresConfirmedFilesAfterTimeout(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	env.do(t, "POST", "/apply", nil)
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	setAdaptiveArmed(t, env, false) // BIRD's own timeout fired
	sabotageDB(t, env, "UPDATE config_versions SET timeout_deadline = '"+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)+"'")

	env.do(t, "GET", "/changes", nil)

	if got := readAdaptiveFile(t, peerPath); got != adaptivePeerConf {
		t.Error("the confirmed file bytes must be back on disk after the auto-revert")
	}
	if _, pendingNow, _ := env.store.PendingConfigVersion(); pendingNow {
		t.Error("the reconciled apply must not stay pending")
	}
	reverted, err := env.store.GetConfigVersion(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reverted.Status != store.ConfigReverted || !strings.Contains(reverted.Message, "Auto-reverted") {
		t.Errorf("version is %q (%q), want it recorded as auto-reverted", reverted.Status, reverted.Message)
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft after the auto-revert = (_, %v, %v), want the draft back", ok, err)
	}
	if !current.Pending() || current.TargetHash != "" {
		t.Errorf("draft after the auto-revert = state %q target %q, want pending without a target",
			current.State, current.TargetHash)
	}
}

// A draft the updater refuses is shown where it is decided, and the apply form is not
// offered: half a draft is never written.
func TestAdaptiveShowsDraftRefusalsInsteadOfAnApplyForm(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	change := neighborDraft("10.77.3.4")
	change.Peers[0].Name = "no_such_peer"
	saveTestDraft(t, env, drafts, change)

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "no protocol bgp or template bgp with this name") {
		t.Error("the page should name the change the updater refuses")
	}
	if strings.Contains(page, `action="/apply"`) {
		t.Error("a refused draft must not offer an apply form")
	}

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "draft cannot be written") {
		t.Errorf("the apply should be refused, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused draft, calls=%v", env.fc.calls)
	}
}

// The first native apply after a mode switch replaces hand-written files. A socket
// declared in one of their includes must still count as declared: otherwise the
// apply would drop the declaration birdy itself writes through.
func TestNativeApplyAfterSwitchSeesControlSocketInInclude(t *testing.T) {
	env := applyReady(t)
	dir := filepath.Dir(env.confPath)
	writeAdaptiveFile(t, env.confPath, "router id 10.99.0.1;\ninclude \"bgp.d/*.conf\";\n")
	writeAdaptiveFile(t, filepath.Join(dir, "bgp.d", "peers.conf"),
		"cli \"/run/birdy/bird.ctl\";\n\nprotocol bgp edge1 {\n  local as 65547;\n  neighbor 198.51.100.1 as 64497;\n  ipv4 { import none; export none; };\n}\n")
	if err := env.store.SaveSettings(store.Settings{
		RouterID: "10.99.0.1", LocalASN: nullInt(65547),
		BirdSocketPath: "/run/birdy/bird.ctl", ListenAddr: "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}
	if rec := env.do(t, "POST", "/apply/adopt", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("adopt: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec := env.do(t, "POST", "/apply", nil)
	if flash := flashOf(rec); !strings.Contains(flash, "cut birdy off the router") {
		t.Errorf("the rendered candidate drops the socket declared in bgp.d, flash=%q", flash)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD must not hear of a refused apply, calls=%v", env.fc.calls)
	}
	if !strings.Contains(readAdaptiveFile(t, env.confPath), `include "bgp.d/*.conf";`) {
		t.Error("a refused apply must not replace the hand-written config")
	}
}
