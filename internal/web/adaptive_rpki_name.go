package web

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/poller"
	"github.com/floreabogdan/birdy/internal/store"
)

const (
	// adaptiveRPKIUnnamedName is what the page shows for a block whose BIRD name
	// birdy has not observed: a neutral dash, never a generated guess.
	adaptiveRPKIUnnamedName = "-"

	adaptiveRPKINameShapeProblem  = "A name is letters, digits and underscores, and does not start with a digit."
	adaptiveRPKINameLengthProblem = "A name is at most 63 characters."
)

// adaptiveRPKILiveNames maps a block's span to the name BIRD currently runs it
// under. It answers only the unambiguous case: one unnamed block and exactly one
// live RPKI protocol the named blocks do not account for. Anything else stays
// unverified.
func adaptiveRPKILiveNames(servers []configmap.RPKIServer, live []poller.RPKIProtocol) map[string]string {
	var unnamed []configmap.RPKIServer
	declared := make(map[string]bool)
	for _, server := range servers {
		if server.Name == "" {
			unnamed = append(unnamed, server)
			continue
		}
		declared[server.Name] = true
	}
	if len(unnamed) != 1 {
		return nil
	}
	var candidates []string
	for _, protocol := range live {
		name := protocol.Summary.Name
		if name != "" && !declared[name] {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) != 1 {
		return nil
	}
	return map[string]string{unnamed[0].Span.String(): candidates[0]}
}

// adaptiveRPKIBirdName is the name BIRD runs a block under: the name the files
// state or, for the one unnamed block, the name birdy observed BIRD assigning.
// Empty means no observed name, so the block has no live protocol to match.
func adaptiveRPKIBirdName(server configmap.RPKIServer, liveNames map[string]string) string {
	if server.Name != "" {
		return server.Name
	}
	return liveNames[server.Span.String()]
}

// adaptiveRPKIDisplayName is the name a page writes for one block: the name the
// files state, the name BIRD was observed running, or a neutral dash.
func adaptiveRPKIDisplayName(name, birdName string) string {
	switch {
	case name != "":
		return name
	case birdName != "":
		return birdName
	}
	return adaptiveRPKIUnnamedName
}

// adaptiveRPKISubject names a block in a page title. An unnamed block with a
// verified name is that name; without one the sentence says it has no name.
func adaptiveRPKISubject(name, birdName string) string {
	switch {
	case name != "":
		return name
	case birdName != "":
		return birdName
	}
	return "the unnamed protocol rpki block"
}

// adaptiveRPKINameOrigin explains the name field. An empty field stages nothing,
// so saving another field never turns an observed BIRD name into config text.
func adaptiveRPKINameOrigin(name string, staged *string) string {
	switch {
	case name != "":
		return "Stated in this block; birdy does not rename a named protocol here."
	case staged != nil:
		return "Staged in the pending draft; the files still declare the block without a name." +
			" An empty field keeps the staged name."
	}
	return ""
}

// adaptiveRPKINameDraft is the name a form adds to an unnamed block. shown is the
// value the form rendered, so an unchanged field stages nothing.
func adaptiveRPKINameDraft(shown, typed string) (*string, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	switch {
	case !birdc.SymbolName(typed):
		return nil, adaptiveRPKINameShapeProblem
	case len(typed) > 63:
		return nil, adaptiveRPKINameLengthProblem
	}
	if problem := store.ControlKeywordError(typed); problem != "" {
		return nil, problem
	}
	return &typed, ""
}
