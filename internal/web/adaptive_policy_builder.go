package web

import (
	"fmt"
	"net/http"

	"github.com/valcryst/birdy-ng/internal/configmap"
	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/store"
)

const adaptivePolicyBuilderTemplate = "adaptive_policy_new.html"

func (s *Server) adaptivePolicyBuilder() adaptivePolicyBuilderView {
	v := adaptivePolicyBuilderView{adaptivePolicyFormView: adaptivePolicyFormView{
		Active: "policies/new", ReadOnly: s.readOnly, IsNew: true, Errs: make(map[string]string),
	}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v
	}
	v.Files, v.File = adaptivePolicyFiles(source)
	held, err := s.readAdaptiveObjectDraft(source)
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
		return v
	}
	v.Why = adaptiveObjectRefusal(v.Draft)
	v.CanSave = v.Why == "" && !v.ReadOnly
	populateAdaptivePolicyBuilder(&v, source, held.Pending)
	return v
}

func (s *Server) handleAdaptivePolicyBuilder(w http.ResponseWriter, r *http.Request) {
	v := s.adaptivePolicyBuilder()
	v.Direction = store.DirImport
	if r.URL.Query().Get("direction") == store.DirExport {
		v.Direction = store.DirExport
	}
	v.loadStructuredPolicyPresets(r.URL.Query().Get("preset"), true)
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, adaptivePolicyBuilderTemplate, v)
}

func (s *Server) handleAdaptivePolicyBuilderPreview(w http.ResponseWriter, r *http.Request) {
	v := s.adaptivePolicyBuilder()
	if !v.CanSave {
		writeJSON(w, previewResp{Err: v.refusal()})
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, previewResp{Err: "Invalid policy form."})
		return
	}
	if _, err := v.structuredPolicyDraft(r.PostForm); err != nil {
		writeJSON(w, previewResp{Err: err.Error(), Fields: v.Errs})
		return
	}
	writeJSON(w, previewResp{Preview: v.Preview})
}

func (v adaptivePolicyBuilderView) refusal() string {
	if v.Err != "" {
		return v.Err
	}
	if v.Why != "" {
		return v.Why
	}
	return "Policy editing is read-only."
}

func (s *Server) handleAdaptivePolicyBuilderSave(w http.ResponseWriter, r *http.Request) {
	if s.refuseRemotePinOnLocalSelection(w, r, adaptivePoliciesPath) {
		return
	}
	if selectedInstanceID(r) != 0 {
		http.Error(w, staleAdaptiveFormRefusal, http.StatusConflict)
		return
	}
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the policies page")
	if !ok {
		return
	}
	defer finish()
	v := s.adaptivePolicyBuilder()
	if !v.CanSave {
		render(w, s.log, adaptivePolicyBuilderTemplate, v)
		return
	}
	change, err := v.structuredPolicyDraft(r.PostForm)
	v.loadStructuredPolicyPresets(r.PostForm.Get("preset"), false)
	v.PresetNotice = v.structuredPresetGap(v.Preset)
	if err != nil {
		v.Err = err.Error()
	} else if v.PresetNotice != "" && r.PostForm.Get("reviewPreset") != "on" {
		v.Err = "Review the changes from the preset before staging this policy."
	}
	if v.Err != "" {
		render(w, s.log, adaptivePolicyBuilderTemplate, v)
		return
	}
	s.stageAdaptivePolicyBuilder(w, r, v, change, shown)
}

func (s *Server) stageAdaptivePolicyBuilder(w http.ResponseWriter, r *http.Request, v adaptivePolicyBuilderView, change configmap.Draft, shown string) {
	staged, outcome, err := s.stagedConfigChange(change, func(pending configmap.Draft) configmap.Draft {
		pending.Policies = append(pending.Policies, change.Policies...)
		pending.Communities = append(pending.Communities, change.Communities...)
		return pending
	}, &shown)
	if err != nil {
		s.serverError(w, "stage the structured policy", err)
		return
	}
	if stagedConfigRefused(outcome) {
		v.Err = adaptiveOutcomeText(outcome)
		render(w, s.log, adaptivePolicyBuilderTemplate, v)
		return
	}
	if problem := s.checkAdaptivePolicyBuilder(r, staged); problem != "" {
		v.Err = problem
		render(w, s.log, adaptivePolicyBuilderTemplate, v)
		return
	}
	s.saveAdaptivePolicyBuilder(w, r, v, staged)
}

func (s *Server) checkAdaptivePolicyBuilder(r *http.Request, staged adaptiveStagedChange) string {
	masked := birdconf.MaskPasswords(staged.candidate.parsed.Logical)
	res := birdconf.Check(r.Context(), s.birdBinary, masked)
	if res.Skipped != "" {
		return "Cannot verify the structured policy with bird -p: " + res.Skipped
	}
	if !res.OK {
		return policyCheckFailure(res, masked)
	}
	return ""
}

func (s *Server) saveAdaptivePolicyBuilder(w http.ResponseWriter, r *http.Request, v adaptivePolicyBuilderView, staged adaptiveStagedChange) {
	outcome, err := s.saveStagedConfigChange(r, staged, func(revision int64) string {
		return fmt.Sprintf("saved pending config draft revision %d: structured policy %s created", revision, v.Name)
	})
	if err != nil {
		s.serverError(w, "save the structured policy", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err = adaptiveOutcomeText(outcome)
		render(w, s.log, adaptivePolicyBuilderTemplate, v)
		return
	}
	s.flashRedirect(w, r, adaptivePoliciesPath, fmt.Sprintf("Staged policy %s (draft revision %d).", v.Name, outcome.Revision), false)
}
