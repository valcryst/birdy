package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const (
	adaptiveRPKINameRequired       = "A new RTR server needs a name; it becomes the BIRD protocol name."
	adaptiveRPKIHostRequired       = "Enter the RTR cache's IPv4 or IPv6 address."
	adaptiveRPKITableChoiceProblem = "Choose a table the config declares for this channel, or leave the channel out."
	adaptiveRPKIChannelMissing     = "Choose at least one ROA table; BIRD refuses a protocol rpki without a channel."
	adaptiveRPKINoROATable         = "The config declares no roa4 and no roa6 table, and birdy does not add one: a new " +
		"protocol rpki would have no table to fill. Declare the table in the config files, then add the server here."
)

func (s *Server) handleAdaptiveRPKINew(w http.ResponseWriter, r *http.Request) {
	v := s.adaptiveRPKINewForm()
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_rpki_form.html", v)
}

func (s *Server) saveAdaptiveRPKICreate(w http.ResponseWriter, r *http.Request, shown string) {
	v := s.adaptiveRPKINewForm()
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_rpki_form.html", v)
		return
	}
	change, valid := adaptiveRPKICreateChange(r, &v)
	if !valid {
		render(w, s.log, "adaptive_rpki_form.html", v)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeRPKIDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveRPKIAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_rpki_form.html", v)
		return
	}
	s.flashRedirect(w, r, adaptiveRPKIPath, fmt.Sprintf(
		"Staged a new RTR server %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

// adaptiveRPKINewForm builds the page that stages a new block. The files decide
// which ROA tables it may bind; a config that declares none keeps the page
// read-only instead of inventing a table.
func (s *Server) adaptiveRPKINewForm() adaptiveRPKIFormView {
	v := adaptiveRPKIFormView{Active: "rpki", ReadOnly: s.readOnly, IsNew: true, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v
	}
	v.fillNewRPKIServer(source.parsed)
	if _, draftOK := s.adaptiveRPKIFormDraftState(source, &v); draftOK && v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "RTR server")
	}
	if v.Why == "" && len(v.ROA4Choices) == 0 && len(v.ROA6Choices) == 0 {
		v.Why = adaptiveRPKINoROATable
	}
	v.CanSave = v.Err == "" && v.Why == ""
	return v
}

func (v *adaptiveRPKIFormView) fillNewRPKIServer(parsed *birdcfg.ParsedConfig) {
	defaults := store.DefaultRPKIServer()
	v.Port = strconv.Itoa(defaults.Port)
	v.HostEditable, v.PortEditable = true, true
	v.HostOrigin = "The address of the RTR cache; birdy writes an IPv4 or IPv6 address literal."
	v.PortOrigin = "The port the cache listens on; RTR over TCP is " + strconv.Itoa(defaults.Port) + "."
	v.Timers = newRPKITimerFields(defaults)
	v.ROA4Choices, v.ROA6Choices, v.ROATableProblems = adaptiveRPKIChannelChoices(parsed)
	v.ROA4Table = adaptiveRPKISingleChoice(v.ROA4Choices)
	v.ROA6Table = adaptiveRPKISingleChoice(v.ROA6Choices)
}

// newRPKITimerFields is the three timer inputs of a new block, filled with the
// values the native page offers. An emptied field stays out of the block, so BIRD's
// default applies.
func newRPKITimerFields(defaults store.RPKIServer) []adaptiveRPKITimerField {
	return []adaptiveRPKITimerField{
		{Keyword: "retry", Label: "Retry", Input: "retry", Value: strconv.Itoa(defaults.Retry),
			Origin: newRPKITimerOrigin("retry"), Editable: true},
		{Keyword: "refresh", Label: "Refresh", Input: "refresh", Value: strconv.Itoa(defaults.Refresh),
			Origin: newRPKITimerOrigin("refresh"), Editable: true},
		{Keyword: "expire", Label: "Expire", Input: "expire", Value: strconv.Itoa(defaults.Expire),
			Origin: newRPKITimerOrigin("expire"), Editable: true},
	}
}

func newRPKITimerOrigin(keyword string) string {
	fallback := adaptiveRPKIExpireDefault
	switch keyword {
	case "retry":
		fallback = adaptiveRPKIRetryDefault
	case "refresh":
		fallback = adaptiveRPKIRefreshDefault
	}
	return "Seconds; an empty field keeps BIRD's default of " + strconv.FormatInt(fallback, 10) + "."
}

func adaptiveRPKIChannelChoices(parsed *birdcfg.ParsedConfig) (roa4, roa6, problems []string) {
	declarations := configmap.TableDeclarations(parsed)
	counts := make(map[string]int, len(declarations))
	for _, declaration := range declarations {
		counts[declaration.Name]++
	}
	for _, declaration := range declarations {
		if declaration.Family != "roa4" && declaration.Family != "roa6" {
			continue
		}
		if counts[declaration.Name] > 1 {
			problem := declaration.Family + " " + declaration.Name +
				": the config declares this name more than once, so birdy will not bind it."
			if !slices.Contains(problems, problem) {
				problems = append(problems, problem)
			}
			continue
		}
		if declaration.Family == "roa4" {
			roa4 = append(roa4, declaration.Name)
			continue
		}
		roa6 = append(roa6, declaration.Name)
	}
	return roa4, roa6, problems
}

func adaptiveRPKISingleChoice(choices []string) string {
	if len(choices) == 1 {
		return choices[0]
	}
	return ""
}

// adaptiveRPKICreateChange reads the new-server form into the change to stage. The
// page checks what BIRD refuses at parse time; whether the name is free and a table
// unambiguous is the updater's check, and its refusal comes back as a blocker.
func adaptiveRPKICreateChange(r *http.Request, v *adaptiveRPKIFormView) (configmap.RPKIServerDraft, bool) {
	change := configmap.RPKIServerDraft{Kind: configmap.ChangeCreate}
	adaptiveRPKICreateEndpoint(r, v, &change)
	adaptiveRPKICreateChannels(r, v, &change)
	adaptiveRPKICreateTimers(r, v, &change)
	if len(v.Errs) == 0 {
		if problem := adaptiveExpireProblem(change, configmap.RPKIServerDraft{}, configmap.RPKIServer{}); problem != "" {
			v.Errs["expire"] = problem
		}
	}
	return change, len(v.Errs) == 0
}

// adaptiveRPKICreateEndpoint reads the name and the cache endpoint of a new block.
// Every part is required: BIRD refuses a block without a name or a remote statement.
func adaptiveRPKICreateEndpoint(r *http.Request, v *adaptiveRPKIFormView, change *configmap.RPKIServerDraft) {
	v.NameInput = strings.TrimSpace(r.FormValue("name"))
	name, problem := adaptiveRPKINameDraft("", v.NameInput)
	if problem == "" && name == nil {
		problem = adaptiveRPKINameRequired
	}
	recordFieldProblem(v.Errs, "name", problem)
	if name != nil {
		change.Name = *name
	}
	v.Host = strings.TrimSpace(r.FormValue("host"))
	host, problem := adaptiveHostDraft("", v.Host)
	if problem == "" && host == nil {
		problem = adaptiveRPKIHostRequired
	}
	recordFieldProblem(v.Errs, "host", problem)
	change.Host = host
	v.Port = strings.TrimSpace(r.FormValue("port"))
	port, problem := adaptivePortDraft("", v.Port)
	if problem == "" && port == nil {
		problem = adaptivePortRangeProblem
	}
	recordFieldProblem(v.Errs, "port", problem)
	change.Port = port
}

func adaptiveRPKICreateChannels(r *http.Request, v *adaptiveRPKIFormView, change *configmap.RPKIServerDraft) {
	v.ROA4Table = strings.TrimSpace(r.FormValue("roa4"))
	roa4, problem := adaptiveRPKIChannelChoice(v.ROA4Table, v.ROA4Choices)
	recordFieldProblem(v.Errs, "roa4", problem)
	change.ROA4Table = roa4
	v.ROA6Table = strings.TrimSpace(r.FormValue("roa6"))
	roa6, problem := adaptiveRPKIChannelChoice(v.ROA6Table, v.ROA6Choices)
	recordFieldProblem(v.Errs, "roa6", problem)
	change.ROA6Table = roa6
	if v.ROA4Table == "" && v.ROA6Table == "" {
		v.Errs["roa4"] = adaptiveRPKIChannelMissing
	}
}

func adaptiveRPKICreateTimers(r *http.Request, v *adaptiveRPKIFormView, change *configmap.RPKIServerDraft) {
	for at := range v.Timers {
		field := &v.Timers[at]
		field.Value = strings.TrimSpace(r.FormValue(field.Input))
		if field.Value == "" {
			continue
		}
		value, problem := adaptiveTimerRange(field.Keyword, field.Value)
		recordFieldProblem(v.Errs, field.Input, problem)
		if problem == "" {
			setRPKITimer(change, field.Keyword, value)
		}
	}
}

// adaptiveRPKIChannelChoice reads one channel field: empty stages no channel of
// that family, a name is a table the page offered.
func adaptiveRPKIChannelChoice(typed string, choices []string) (*string, string) {
	if typed == "" {
		return nil, ""
	}
	if !slices.Contains(choices, typed) {
		return nil, adaptiveRPKITableChoiceProblem
	}
	return &typed, ""
}
