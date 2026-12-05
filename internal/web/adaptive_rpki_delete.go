package web

import (
	"fmt"
	"net/http"

	"github.com/floreabogdan/birdy/internal/configmap"
)

func (s *Server) handleAdaptiveRPKIDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the RPKI page")
	if !ok {
		return
	}
	defer finish()
	if s.refuseRemotePinOnLocalSelection(w, r, adaptiveRPKIPath) {
		return
	}
	segment := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptiveRPKIPath, "The removal of "+adaptiveRPKIRemovalSubject(segment)+
			" was not staged: "+err.Error(), true)
		return
	}
	server, found, problem := adaptiveRPKIServerBySegment(configmap.ProjectConfig(source.parsed).RPKIServers, segment)
	if !found {
		http.NotFound(w, r)
		return
	}
	if problem != "" {
		s.flashRedirect(w, r, adaptiveRPKIPath, "The removal of "+adaptiveRPKIRemovalSubject(segment)+
			" was not staged: "+problem, true)
		return
	}
	subject := adaptiveRPKIRemovalSubject(server.Name)
	change := configmap.RPKIServerDraft{Name: server.Name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeRPKIDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveRPKIAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptiveRPKIPath, "The removal of "+subject+
			" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptiveRPKIPath, fmt.Sprintf(
		"Staged the removal of %s (draft revision %d). The ROA tables and the filters stay.",
		subject, outcome.Revision), false)
}

func adaptiveRPKIRemovalSubject(name string) string {
	switch name {
	case "", unnamedRPKISegment:
		return "the unnamed protocol rpki block"
	}
	return "RTR server " + name
}

// adaptiveRPKIRemovalConfirm is the confirmation a removal asks for. last is true
// when the pending draft leaves no other feed, so an apply empties every ROA table
// the config still declares.
func adaptiveRPKIRemovalConfirm(name string, last bool) string {
	subject := adaptiveRPKIRemovalSubject(name)
	if last {
		return "Stage the removal of " + subject + "? This would remove the last RTR server. " +
			"Its ROA tables will lose their RTR data on apply. The table declarations and filters stay."
	}
	return "Stage the removal of " + subject + "? Affected tables lose this server's ROAs on apply. " +
		"The table declarations and filters stay."
}

func adaptiveRPKIFeedCount(servers []configmap.RPKIServer, staged map[string]configmap.RPKIServerDraft) int {
	declared := make(map[string]bool, len(servers))
	count := 0
	for _, server := range servers {
		declared[server.Name] = true
		if staged[server.Name].Kind != configmap.ChangeDelete {
			count++
		}
	}
	for name, change := range staged {
		if change.Kind == configmap.ChangeCreate && !declared[name] {
			count++
		}
	}
	return count
}
