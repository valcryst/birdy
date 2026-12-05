package web

import (
	"fmt"
	"net/http"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptivePoliciesPath = "/policies"

// adaptivePolicyCreateUnsupported is what the create routes and the list note say.
// Adaptive mode has no canonical block to stage: the updater writes filter code for
// no change at all, so a create form would have to invent code birdy cannot check.
// One sentence, so the page and the routes cannot drift apart.
const adaptivePolicyCreateUnsupported = "birdy stages no new filter: a filter's body is code, and the config updater writes none. " +
	"Add the filter block to your config file; birdy lists it here and never rewrites it."

// adaptivePolicyEditUnsupported answers the native edit route. Rendering the policy
// form would offer fields whose values are turned into filter code on save, and no
// adaptive write path may do that.
const adaptivePolicyEditUnsupported = "A filter body is code: birdy shows it read-only on the policies page and never rewrites it. " +
	"Nothing was changed."

type adaptivePolicyRow struct {
	Name  string
	Where string
	// Body is the filter block as the file writes it, masked before it reaches the
	// template; a body is code and never an editable field. Empty when the mask
	// cannot prove where a secret ends.
	Body string
	// ReadOnlyReason names why no draft can address this row; empty when the name
	// is declared exactly once.
	ReadOnlyReason string
	PendingRemoval bool
}

type adaptivePoliciesView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	// CreateNote explains why the list offers no create.
	CreateNote string
	Policies   []adaptivePolicyRow
	Pager      Pager
	Draft      *adaptiveDraftStatus
	DraftErr   string
	DraftView  string
}

func (s *Server) handleAdaptivePoliciesList(w http.ResponseWriter, r *http.Request) {
	v := adaptivePoliciesView{Active: "policies", ReadOnly: s.readOnly,
		CreateNote: adaptivePolicyCreateUnsupported, Flash: s.flashMsg(w, r)}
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

// handleAdaptivePolicyCreateRefusal answers the native create form and its save.
// Neither stages a draft, and neither may reach the store: a policy row would
// become filter code on the next native apply, which is exactly the translation
// adaptive mode does not do.
func (s *Server) handleAdaptivePolicyCreateRefusal(w http.ResponseWriter, r *http.Request) {
	s.flashRedirect(w, r, adaptivePoliciesPath, adaptivePolicyCreateUnsupported, true)
}

// handleAdaptivePolicyEditRefusal answers the native edit form. A name the files do
// not declare is a 404, as on the native page; a declared one only says where it is
// shown.
func (s *Server) handleAdaptivePolicyEditRefusal(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptivePoliciesPath, "The filter could not be read: "+err.Error(), true)
		return
	}
	if _, found, problem := adaptivePolicyIn(source, name); problem != "" {
		s.flashRedirect(w, r, adaptivePoliciesPath, problem+" Nothing was changed.", true)
		return
	} else if !found {
		http.NotFound(w, r)
		return
	}
	s.flashRedirect(w, r, adaptivePoliciesPath, adaptivePolicyEditUnsupported, true)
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
	s.flashRedirect(w, r, adaptivePoliciesPath, fmt.Sprintf("Staged the removal of %s (draft revision %d). "+
		"The config files and BIRD stay as they are until you apply it under Changes.", name, outcome.Revision), false)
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
		row := adaptivePolicyRow{Name: policy.Name, Where: policy.Span.String(),
			Body: adaptivePolicyBody(source.parsed, policy.Span)}
		if declared[policy.Name] > 1 {
			row.ReadOnlyReason = adaptivePolicyDuplicateProblem(policy.Name)
		}
		if change, changed := staged[policy.Name]; changed && change.Kind == configmap.ChangeDelete {
			row.PendingRemoval = true
		}
		rows = append(rows, row)
	}
	return rows
}

// adaptivePolicyBody reads a filter block out of the file its span names. The
// projection keeps only the declaration's head, so the block comes from the span,
// masked by the helper the Changes page uses; unprovable secret extents withhold it.
func adaptivePolicyBody(parsed *birdcfg.ParsedConfig, span birdcfg.Span) string {
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil || file.Source.Path != span.File {
			continue
		}
		return maskedStructureCode(file.Source.Text, span)
	}
	return ""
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
// addressed by name, shared by the list and the removal so both say the same.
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
	return fmt.Sprintf("saved pending config draft revision %d: filter %s removed", revision, change.Name)
}
