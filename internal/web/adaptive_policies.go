package web

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptivePoliciesPath = "/policies"

// adaptiveFilterKind classifies a filter the config files declare. birdy did not
// generate it, so the page calls it custom; the native library's rows are a
// separate model and do not appear on this page.
const adaptiveFilterKind = "CUSTOM"

// errAdaptivePolicyMissing is a filter name the config files do not declare; the
// page answers 404 like it does for a name the native model does not hold.
var errAdaptivePolicyMissing = errors.New("adaptive filter not found")

type adaptivePolicyRow struct {
	Name string
	Kind string
	// ReadOnlyReason names why no draft can address this row; empty when the name
	// is declared exactly once.
	ReadOnlyReason string
	// PendingEdit and PendingRemoval mark what a pending draft stages; the files
	// still declare the filter as it stands.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptivePoliciesView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Policies  []adaptivePolicyRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

// adaptivePolicyFile is one file a new filter can be written to. Path is what the
// form posts and the updater matches against the parsed config; Label is the
// config-relative name the select shows.
type adaptivePolicyFile struct {
	Path  string
	Label string
}

type adaptivePolicyFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	IsNew    bool
	Name     string
	// Files and File are the create-only placement choice: a filter has to be
	// read after the functions it calls and before the channels that name it.
	Files []adaptivePolicyFile
	File  string
	// Body is the filter body as the file writes it, or what a refused save posted.
	Body string
	// Block is the block the draft would write, for the page's preview.
	Block string
	// Functions are the functions the config declares, offered for insertion.
	Functions      []string
	PendingRemoval bool
	// Err stops the form because the files cannot be read; Why is a refusal that
	// leaves the page readable.
	Err       string
	Why       string
	CanSave   bool
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	// staged is what the pending draft already does to a filter, keyed by name;
	// the template has no use for it.
	staged map[string]configmap.PolicyDraft
}

func (s *Server) handleAdaptivePoliciesList(w http.ResponseWriter, r *http.Request) {
	v := adaptivePoliciesView{Active: "policies", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_policies.html", v)
		return
	}
	state := adaptiveAuthorship(source)
	v.Ownership = state.String()
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.DraftErr = err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.CanEdit = err == nil && adaptiveObjectRefusal(state, v.Draft, "filter") == ""
	v.Policies = pageModelRows(r, adaptivePolicyRows(source, held.Pending), &v.Pager)
	render(w, s.log, "adaptive_policies.html", v)
}

// handleAdaptivePolicyForm renders the create form for an empty name and the edit
// form for a filter the files declare. The body is the config's code, not a set of
// model fields: nothing here turns the native policy model into filter code.
func (s *Server) handleAdaptivePolicyForm(w http.ResponseWriter, r *http.Request, name string) {
	v, err := s.adaptivePolicyForm(name)
	switch {
	case errors.Is(err, errAdaptivePolicyMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive filter", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_policy_form.html", v)
}

// handleAdaptivePolicySave stages a new or changed filter as the pending draft. It
// writes no config file and no model row.
func (s *Server) handleAdaptivePolicySave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the policies page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptivePoliciesPath, remoteModelPeerPinChanged, true)
		return
	}
	v, err := s.adaptivePolicyForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptivePolicyMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive filter", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_policy_form.html", v)
		return
	}
	change, unchanged, valid := adaptivePolicyChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_policy_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptivePoliciesPath, "The form changed nothing on "+v.Name+"; nothing was saved.", false)
		return
	}
	staged, outcome, err := s.stagedConfigChange(configmap.Draft{Policies: []configmap.PolicyDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergePolicyDraft(pending, change) }, &shown)
	if err != nil {
		s.serverError(w, "stage the config draft", err)
		return
	}
	if stagedConfigRefused(outcome) {
		s.renderPolicySaveRefusal(w, v, outcome)
		return
	}
	s.saveCheckedPolicyDraft(w, r, v, change, staged)
}

// saveCheckedPolicyDraft runs the apply's own checker on the candidate before the
// draft is stored. A body is code, so an undefined symbol or a filter placed after
// the channel that names it is refused while the form still holds the text.
func (s *Server) saveCheckedPolicyDraft(w http.ResponseWriter, r *http.Request, v adaptivePolicyFormView,
	change configmap.PolicyDraft, staged adaptiveStagedChange) {
	// The check runs on the masked candidate, and so does the line report: a
	// password near the refused statement must not reach the form.
	masked := birdconf.MaskPasswords(staged.candidate.parsed.Logical)
	if res := birdconf.Check(r.Context(), s.birdBinary, masked); !res.OK && res.Skipped == "" {
		v.Err = policyCheckFailure(res, masked)
		v.Block = configmap.FilterBlockText(v.Name, v.Body)
		render(w, s.log, "adaptive_policy_form.html", v)
		return
	}
	outcome, err := s.saveStagedConfigChange(r, staged, func(revision int64) string {
		return adaptivePolicyAudit(revision, change)
	})
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.renderPolicySaveRefusal(w, v, outcome)
		return
	}
	message := fmt.Sprintf("Staged a change to %s (draft revision %d).", change.Name, outcome.Revision)
	if change.Kind == configmap.ChangeCreate {
		message = fmt.Sprintf("Staged a new policy %s (draft revision %d).", change.Name, outcome.Revision)
	}
	s.flashRedirect(w, r, adaptivePoliciesPath, message, false)
}

// policyCheckFailure reports what bird -p refused and the candidate line it named,
// so the form shows the code that failed instead of a line number in a file the
// operator never sees.
func policyCheckFailure(res birdconf.CheckResult, candidate string) string {
	message := "bird -p rejected the filter: " + res.Output
	if line := policyCheckLine(res.Output, candidate); line != "" {
		message += "\n" + line
	}
	return message
}

// policyCheckLine reads the line number out of bird's own report; a message that
// names none keeps the raw output only.
func policyCheckLine(output, candidate string) string {
	const prefix = "bird.conf:"
	at := strings.Index(output, prefix)
	if at < 0 {
		return ""
	}
	rest := output[at+len(prefix):]
	end := strings.IndexByte(rest, ':')
	if end < 0 {
		return ""
	}
	number, err := strconv.Atoi(rest[:end])
	if err != nil {
		return ""
	}
	for _, line := range candidateLines(candidate) {
		if line.Number == number {
			return line.Text
		}
	}
	return ""
}

func (s *Server) renderPolicySaveRefusal(w http.ResponseWriter, v adaptivePolicyFormView, outcome adaptiveSaveOutcome) {
	v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
	v.CanSave = v.Err == "" && v.Why == ""
	v.Block = configmap.FilterBlockText(v.Name, v.Body)
	render(w, s.log, "adaptive_policy_form.html", v)
}

// handleAdaptivePolicyDelete stages the removal of one filter block. The updater
// refuses a name another statement still uses, because BIRD resolves a filter name
// where it stands; the page reports that refusal and stages nothing.
func (s *Server) handleAdaptivePolicyDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the policies page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptivePoliciesPath, remoteModelPeerPinChanged, true)
		return
	}
	name := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptivePoliciesPath, "The removal of "+name+" was not staged: "+err.Error(), true)
		return
	}
	if _, found, problem := adaptivePolicyIn(source, name); problem != "" {
		s.flashRedirect(w, r, adaptivePoliciesPath, problem+" Nothing was staged.", true)
		return
	} else if !found {
		http.NotFound(w, r)
		return
	}
	change := configmap.PolicyDraft{Name: name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{Policies: []configmap.PolicyDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergePolicyDraft(pending, change) },
		shown, func(revision int64) string { return adaptivePolicyAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptivePoliciesPath, "The removal of "+name+" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptivePoliciesPath, fmt.Sprintf("Staged the removal of %s (draft revision %d).", name, outcome.Revision), false)
}

// adaptivePolicyForm reads the files once and builds the page of one filter; an
// empty name is the create form.
func (s *Server) adaptivePolicyForm(name string) (adaptivePolicyFormView, error) {
	v := adaptivePolicyFormView{Active: "policies", ReadOnly: s.readOnly, IsNew: name == "", Name: name, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	v.Files, v.File = adaptivePolicyFiles(source)
	v.Functions = adaptivePolicyFunctions(source.parsed)
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.staged = stagedPolicies(held.Pending)
	if !v.IsNew {
		if err := fillPolicyFormBody(&v, source); err != nil {
			return v, err
		}
	}
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "filter")
	}
	if v.Why == "" && v.PendingRemoval {
		v.Why = "A pending draft removes this filter. Apply or discard that draft under Changes first."
	}
	v.CanSave = v.Why == ""
	if v.Name != "" {
		v.Block = configmap.FilterBlockText(v.Name, v.Body)
	}
	return v, nil
}

// fillPolicyFormBody shows the code the file carries and what the pending draft
// already stages for it. A name the files do not declare comes back as
// errAdaptivePolicyMissing, so the page answers 404 rather than offering a save the
// updater would refuse.
func fillPolicyFormBody(v *adaptivePolicyFormView, source adaptiveConfig) error {
	policy, found, problem := adaptivePolicyIn(source, v.Name)
	switch {
	case problem != "":
		v.Why = problem
	case !found:
		return errAdaptivePolicyMissing
	default:
		v.Body = policy.Text
	}
	if change, staged := v.staged[v.Name]; staged {
		v.PendingRemoval = change.Kind == configmap.ChangeDelete
		if change.Kind == configmap.ChangeUpdate && change.Body != nil {
			v.Body = *change.Body
		}
	}
	return nil
}

// adaptivePolicyChangeFromForm reads the posted fields into the change to stage.
// unchanged is true when an edit posts the body the form showed.
func adaptivePolicyChangeFromForm(r *http.Request, v *adaptivePolicyFormView) (change configmap.PolicyDraft, unchanged, valid bool) {
	shownBody := v.Body
	v.Body = configmap.TrimFilterBody(r.FormValue("body"))
	if v.IsNew {
		v.Name = strings.TrimSpace(r.FormValue("name"))
		v.File = strings.TrimSpace(r.FormValue("file"))
		if problem := newFilterNameProblem(v); problem != "" {
			v.Errs["name"] = problem
		}
		if problem := filterTargetFileProblem(v); problem != "" {
			v.Errs["file"] = problem
		}
	}
	if v.Body == "" {
		v.Errs["body"] = "A filter needs at least one statement."
	}
	if len(v.Errs) != 0 {
		v.Block = configmap.FilterBlockText(v.Name, v.Body)
		return change, false, false
	}
	if !v.IsNew && v.Body == shownBody {
		return change, true, true
	}
	body := v.Body
	change = configmap.PolicyDraft{Name: v.Name, Kind: configmap.ChangeUpdate, Body: &body}
	if v.IsNew {
		change.Kind, change.File = configmap.ChangeCreate, v.File
	}
	return change, false, true
}

// newFilterNameProblem checks what the updater does not: the shape of the name, the
// words BIRD's command line takes, and a name the draft already changes. Names the
// files declare are the updater's to refuse.
func newFilterNameProblem(v *adaptivePolicyFormView) string {
	switch {
	case v.Name == "":
		return "A policy needs a name."
	case !birdc.SymbolName(v.Name):
		return "A name is letters, digits and underscores, and does not start with a digit."
	}
	if _, staged := v.staged[v.Name]; staged {
		return "A pending draft already changes a filter with this name."
	}
	return store.ControlKeywordError(v.Name)
}

func filterTargetFileProblem(v *adaptivePolicyFormView) string {
	for _, file := range v.Files {
		if file.Path == v.File {
			return ""
		}
	}
	return "Choose a file of this config."
}

// adaptivePolicyFiles lists the files a new filter can go into, entry file first,
// with config-relative labels. Path stays the parser's own, because that is what
// the updater matches against the config it rewrites.
//
// The preselected file holds the config's first BGP block: a filter belongs in
// front of the channels that name it, and the functions it calls are normally
// read before the peers. A body that calls something declared later is refused by
// the save's bird -p check, so the operator can pick another file then.
func adaptivePolicyFiles(source adaptiveConfig) ([]adaptivePolicyFile, string) {
	root := ""
	if source.parsed.Root != nil && source.parsed.Root.Source != nil {
		root = filepath.Dir(source.parsed.Root.Source.Path)
	}
	files := make([]adaptivePolicyFile, 0, len(source.parsed.Files))
	for at, file := range source.parsed.Files {
		if file.Source == nil {
			continue
		}
		label := file.Source.Path
		if root != "" {
			// A layout filepath cannot relate keeps the absolute path; the value
			// posted stays the same either way.
			if relative, err := filepath.Rel(root, file.Source.Path); err == nil {
				label = relative
			}
		}
		if at == 0 {
			label += " (entry file)"
		}
		files = append(files, adaptivePolicyFile{Path: file.Source.Path, Label: label})
	}
	entry := ""
	if len(files) > 0 {
		entry = files[0].Path
	}
	if peerFile := adaptiveFirstBGPFile(source.parsed); peerFile != "" {
		entry = peerFile
	}
	return files, entry
}

// adaptiveFirstBGPFile names the file of the first protocol bgp or template bgp
// block in read order, so a new filter defaults to where it can be named.
func adaptiveFirstBGPFile(parsed *birdcfg.ParsedConfig) string {
	for _, file := range parsed.Files {
		if file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeProtocol && node.Kind != birdcfg.NodeTemplate {
				continue
			}
			if len(node.Head) >= 2 && node.Head[1].Text == "bgp" {
				return file.Source.Path
			}
		}
	}
	return ""
}

// adaptivePolicyFunctions names every function the config declares, so a body can
// call one that stands in the operator's own files.
func adaptivePolicyFunctions(parsed *birdcfg.ParsedConfig) []string {
	seen := make(map[string]bool)
	var names []string
	for _, file := range parsed.Files {
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeFunction || len(node.Head) < 2 {
				continue
			}
			name := node.Head[1].Text
			if seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// adaptivePolicyRows lists every named filter the files declare. A name declared
// twice stays one row per declaration and carries the reason no draft can address
// it, because a removal names a filter and the updater refuses the double.
func adaptivePolicyRows(source adaptiveConfig, pending configmap.Draft) []adaptivePolicyRow {
	policies := configmap.ProjectConfig(source.parsed).Policies
	declared := make(map[string]int, len(policies))
	for _, policy := range policies {
		declared[policy.Name]++
	}
	staged := stagedPolicies(pending)
	rows := make([]adaptivePolicyRow, 0, len(policies))
	for _, policy := range policies {
		row := adaptivePolicyRow{Name: policy.Name, Kind: adaptiveFilterKind}
		if declared[policy.Name] > 1 {
			row.ReadOnlyReason = adaptivePolicyDuplicateProblem(policy.Name)
		}
		if change, changed := staged[policy.Name]; changed {
			row.PendingEdit = change.Kind == configmap.ChangeUpdate
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		rows = append(rows, row)
	}
	return rows
}

// adaptivePolicyIn finds one filter in the projection. A name the config declares
// twice returns the reason no draft can address it, so the page says it before the
// updater does.
func adaptivePolicyIn(source adaptiveConfig, name string) (policy configmap.Policy, found bool, problem string) {
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).Policies {
		if candidate.Name == name {
			policy = candidate
			count++
		}
	}
	switch count {
	case 1:
		return policy, true, ""
	case 0:
		return configmap.Policy{}, false, ""
	}
	return configmap.Policy{}, false, adaptivePolicyDuplicateProblem(name)
}

// adaptivePolicyDuplicateProblem is the one reason a filter block cannot be
// addressed by name, shared by the list and the form so both say the same.
func adaptivePolicyDuplicateProblem(name string) string {
	return "The config declares " + name + " more than once, so no draft can address it."
}

func stagedPolicies(pending configmap.Draft) map[string]configmap.PolicyDraft {
	staged := make(map[string]configmap.PolicyDraft, len(pending.Policies))
	for _, change := range pending.Policies {
		staged[change.Name] = change
	}
	return staged
}

func mergePolicyDraft(pending configmap.Draft, change configmap.PolicyDraft) configmap.Draft {
	merged := pending
	merged.Policies = mergeNamedDraft(pending.Policies, change,
		func(policy configmap.PolicyDraft) string { return policy.Name },
		func(_, change configmap.PolicyDraft) configmap.PolicyDraft { return change })
	return merged
}

// adaptivePolicyAudit says filter, the word the config files use; the native model
// calls the same block a policy, and this action never touches that model.
func adaptivePolicyAudit(revision int64, change configmap.PolicyDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: filter %s", revision, change.Name)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		return message + " created"
	}
	return message + " updated"
}
