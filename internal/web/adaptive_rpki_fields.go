package web

import (
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// Messages of the RTR form. Each is one literal, so a sentence read in the UI greps back
// to its origin.
const (
	adaptiveHostShapeProblem      = "An RTR host is a single IPv4 or IPv6 address."
	adaptivePortRangeProblem      = "An RTR port is a whole number between 1 and 65535."
	adaptiveTimerShapeProblem     = "A timer is a whole number of seconds."
	adaptiveRetryRangeProblem     = "A retry interval is 1 to 7200 seconds; BIRD refuses a config outside that."
	adaptiveRefreshRangeProblem   = "A refresh interval is 1 to 86400 seconds; BIRD refuses a config outside that."
	adaptiveExpireRangeProblem    = "An expire interval is 600 to 172800 seconds; BIRD refuses a config outside that."
	adaptiveExpireOutlastsRefresh = "Expire has to be longer than refresh, or the ROA table times out " +
		"between updates and every route comes back unknown."
)

// BIRD's documented defaults for the two intervals whose order decides whether the
// ROA table survives an unreachable cache; a block that states neither runs exactly
// these.
const (
	adaptiveRPKIRefreshDefault int64 = 3600
	adaptiveRPKIExpireDefault  int64 = 7200
)

// pendingRPKIFields is what a pending draft stages as field values; a draft that removes
// the block stages none of them.
func pendingRPKIFields(draft configmap.RPKIServerDraft) configmap.RPKIServerDraft {
	if draft.Kind != configmap.ChangeUpdate {
		return configmap.RPKIServerDraft{}
	}
	return draft
}

// adaptiveRPKIHostValue fills the endpoint field and reports whether the form may
// rewrite the host: the updater edits the "remote" statement that is there, and it writes
// an address literal only.
func adaptiveRPKIHostValue(v *adaptiveRPKIFormView, server configmap.RPKIServer, staged configmap.RPKIServerDraft) bool {
	if construct, found := rpkiStatementProblem(server.Unsupported, "remote"); found {
		v.HostOrigin = "The remote statement is one birdy cannot rewrite: " + construct.Reason
		return false
	}
	if server.Host.Origin == 0 {
		v.HostOrigin = "The block states no remote statement; birdy only rewrites an endpoint the block already carries."
		return false
	}
	v.Host = server.Host.Value
	v.HostOrigin = "Stated in this block (" + server.Host.Span.String() +
		"). An IPv4 or IPv6 address; an unchanged field keeps it."
	if _, err := netip.ParseAddr(server.Host.Value); err != nil {
		v.HostOrigin = "The block names " + server.Host.Value + ". birdy writes only an IPv4 or IPv6 address here," +
			" so the field stays read-only."
		return false
	}
	if staged.Host != nil {
		v.Host = *staged.Host
		v.HostOrigin = "Staged in the pending draft; the files still spell " + server.Host.Value + "."
	}
	return true
}

// adaptiveRPKIPortValue fills the port field and reports whether the updater may rewrite
// it. It rewrites the port the remote statement states; it adds none.
func adaptiveRPKIPortValue(v *adaptiveRPKIFormView, server configmap.RPKIServer, staged configmap.RPKIServerDraft) bool {
	if construct, found := rpkiStatementProblem(server.Unsupported, "remote"); found {
		v.PortOrigin = "The remote statement is one birdy cannot rewrite: " + construct.Reason
		return false
	}
	if server.Port.Origin == 0 {
		v.PortOrigin = "The remote statement carries no port, so BIRD uses " + strconv.Itoa(defaultRTRPort("")) +
			"; birdy does not add the statement."
		return false
	}
	v.Port = server.Port.Value
	v.PortOrigin = "Stated in this block (" + server.Port.Span.String() + "); an unchanged field keeps it."
	if staged.Port != nil {
		v.Port = strconv.FormatInt(*staged.Port, 10)
		v.PortOrigin = "Staged in the pending draft; the files still spell " + server.Port.Value + "."
	}
	return true
}

// adaptiveRPKITimerFields fills the three timers in the order BIRD's manual reads them.
func adaptiveRPKITimerFields(server configmap.RPKIServer, staged configmap.RPKIServerDraft) []adaptiveRPKITimerField {
	fields := []adaptiveRPKITimerField{
		{Keyword: "retry", Label: "Retry", stated: server.Retry, staged: staged.Retry},
		{Keyword: "refresh", Label: "Refresh", stated: server.Refresh, staged: staged.Refresh},
		{Keyword: "expire", Label: "Expire", stated: server.Expire, staged: staged.Expire},
	}
	refresh, expire := rpkiIntervalProof(server, staged)
	for at := range fields {
		field := &fields[at]
		field.fill(server.Unsupported)
		switch field.Keyword {
		case "refresh":
			field.refuseUnprovenPair("expire", expire)
		case "expire":
			field.refuseUnprovenPair("refresh", refresh)
		}
	}
	return fields
}

// fill reads one timer from the block and the pending draft. A timer the block does not
// state stays BIRD's default: the updater rewrites values, it adds no statement.
func (f *adaptiveRPKITimerField) fill(constructs []configmap.UnsupportedConstruct) {
	f.Input = f.Keyword
	if construct, found := rpkiStatementProblem(constructs, f.Keyword); found {
		f.Value = f.stated.Value
		f.Origin = "The " + f.Keyword + " statement is one birdy cannot rewrite: " + construct.Reason
		return
	}
	if f.stated.Origin == 0 {
		f.Origin = "The block states no " + f.Keyword + "; BIRD uses its default, and birdy only rewrites a" +
			" statement the block already carries."
		if inherited := rpkiHeadReason(constructs); inherited != "" {
			f.Origin = "The block declares from a template or another protocol, so the " + f.Keyword +
				" it runs is not readable here; birdy only rewrites a statement this block carries."
		}
		return
	}
	f.Value = f.stated.Value
	f.Origin = "Stated in this block (" + f.stated.Span.String() + "). Seconds; an unchanged field keeps it."
	f.Editable = true
	if f.staged != nil {
		f.Value = strconv.FormatInt(*f.staged, 10)
		f.Origin = "Staged in the pending draft; the files still spell " + f.stated.Value + "."
	}
}

// refuseUnprovenPair keeps a timer read-only while the interval it has to stay
// ordered against cannot be read: staging one half of the pair alone could leave the
// ROA table timing out between updates.
func (f *adaptiveRPKITimerField) refuseUnprovenPair(partner string, proof rpkiTimerProof) {
	if !f.Editable || proof.known {
		return
	}
	comparison := "expire outlasts it"
	if f.Keyword == "refresh" {
		comparison = "refresh stays below it"
	}
	f.Editable = false
	f.Origin = "The " + partner + " this block runs is not readable (" + proof.problem + "), so birdy cannot" +
		" check that " + comparison + ". The field stays read-only."
}

// rpkiTimerProof is one half of the refresh/expire pair as the block ends up running
// it. known is false where birdy cannot read the value, and problem names why.
type rpkiTimerProof struct {
	value   int64
	known   bool
	problem string
}

// rpkiIntervalProof reads the two intervals a save has to keep ordered: a value the
// draft stages, else the statement the block states, else BIRD's documented default.
func rpkiIntervalProof(server configmap.RPKIServer, merged configmap.RPKIServerDraft) (refresh, expire rpkiTimerProof) {
	refreshSource := rpkiTimerSource{
		keyword: "refresh", staged: merged.Refresh, stated: server.Refresh, fallback: adaptiveRPKIRefreshDefault,
	}
	expireSource := rpkiTimerSource{
		keyword: "expire", staged: merged.Expire, stated: server.Expire, fallback: adaptiveRPKIExpireDefault,
	}
	return rpkiIntervalValue(server.Unsupported, refreshSource), rpkiIntervalValue(server.Unsupported, expireSource)
}

// rpkiTimerSource is where one interval of the pair can come from: what the pending
// draft stages, what the block states, or the default BIRD runs.
type rpkiTimerSource struct {
	keyword  string
	staged   *int64
	stated   configmap.ModelValue
	fallback int64
}

// rpkiIntervalValue resolves one interval and reports what keeps it unreadable. A
// stated value wins over the default because BIRD applies the block's own statement
// after copying the parent's config.
func rpkiIntervalValue(constructs []configmap.UnsupportedConstruct, timer rpkiTimerSource) rpkiTimerProof {
	if construct, found := rpkiStatementProblem(constructs, timer.keyword); found {
		return rpkiTimerProof{problem: construct.Reason}
	}
	if timer.staged != nil {
		return rpkiTimerProof{value: *timer.staged, known: true}
	}
	if timer.stated.Origin != 0 {
		value, err := strconv.ParseInt(strings.TrimSpace(timer.stated.Value), 10, 64)
		if err != nil {
			return rpkiTimerProof{problem: "the " + timer.keyword + " statement is not a plain number"}
		}
		return rpkiTimerProof{value: value, known: true}
	}
	if inherited := rpkiHeadReason(constructs); inherited != "" {
		return rpkiTimerProof{problem: inherited}
	}
	return rpkiTimerProof{value: timer.fallback, known: true}
}

// rpkiHeadReason returns the reason a block's head leaves its inherited values out of
// reach, or an empty string when the block states everything it runs.
func rpkiHeadReason(constructs []configmap.UnsupportedConstruct) string {
	for _, construct := range constructs {
		if construct.Kind == configmap.UnsupportedBlock && construct.Keyword == "protocol" {
			return construct.Reason
		}
	}
	return ""
}

// rpkiStatementProblem is the construct that keeps the updater from rewriting one
// statement of the block. The projection reports a duplicated or differently shaped
// statement under the statement's own keyword.
func rpkiStatementProblem(constructs []configmap.UnsupportedConstruct, keyword string) (configmap.UnsupportedConstruct, bool) {
	for _, construct := range constructs {
		if construct.Keyword == keyword {
			return construct, true
		}
	}
	return configmap.UnsupportedConstruct{}, false
}

// adaptiveRPKIChangeFromForm reads the posted fields into the change to stage. unchanged
// is true when an edit posts the values the form showed.
func adaptiveRPKIChangeFromForm(r *http.Request, v *adaptiveRPKIFormView) (change configmap.RPKIServerDraft,
	unchanged, valid bool) {
	change = configmap.RPKIServerDraft{Name: v.Name, Kind: configmap.ChangeUpdate}
	changed := false
	if v.NameEditable {
		name, problem := adaptiveRPKINameDraft(v.NameInput, r.FormValue("name"))
		recordFieldProblem(v.Errs, "name", problem)
		if name != nil {
			change.NewName, changed = name, true
		}
	}
	if v.HostEditable {
		host, problem := adaptiveHostDraft(v.Host, r.FormValue("host"))
		recordFieldProblem(v.Errs, "host", problem)
		if host != nil {
			change.Host, changed = host, true
		}
	}
	if v.PortEditable {
		port, problem := adaptivePortDraft(v.Port, r.FormValue("port"))
		recordFieldProblem(v.Errs, "port", problem)
		if port != nil {
			change.Port, changed = port, true
		}
	}
	changed = adaptiveTimerChanges(r, v, &change) || changed
	if len(v.Errs) != 0 {
		return configmap.RPKIServerDraft{}, false, false
	}
	if problem := adaptiveExpireProblem(change, v.stagedServer, v.server); problem != "" {
		v.Errs["expire"] = problem
		return configmap.RPKIServerDraft{}, false, false
	}
	return change, !changed, true
}

// recordFieldProblem keeps a refusal only where there is one, so an empty value never
// reads as an error later.
func recordFieldProblem(errs map[string]string, input, problem string) {
	if problem != "" {
		errs[input] = problem
	}
}

// adaptiveTimerChanges folds the three timer fields into the draft and reports whether one
// of them stages a number. A field it refuses lands in Errs, which is what stops the save.
func adaptiveTimerChanges(r *http.Request, v *adaptiveRPKIFormView, change *configmap.RPKIServerDraft) bool {
	changed := false
	for at := range v.Timers {
		field := &v.Timers[at]
		if !field.Editable {
			continue
		}
		value, problem := adaptiveTimerDraft(field.Keyword, field.Value, r.FormValue(field.Input))
		recordFieldProblem(v.Errs, field.Input, problem)
		if value == nil {
			continue
		}
		changed = true
		switch field.Keyword {
		case "retry":
			change.Retry = value
		case "refresh":
			change.Refresh = value
		case "expire":
			change.Expire = value
		}
	}
	return changed
}

// adaptiveHostDraft is the address a form stages for the RTR endpoint. A host name is no
// value the updater writes: it rewrites "remote" with an address literal.
func adaptiveHostDraft(shown, typed string) (*string, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	address, err := netip.ParseAddr(typed)
	if err != nil {
		return nil, adaptiveHostShapeProblem
	}
	if current, err := netip.ParseAddr(strings.TrimSpace(shown)); err == nil && current == address {
		return nil, ""
	}
	return &typed, ""
}

// adaptivePortDraft is the port a form stages for the RTR endpoint.
func adaptivePortDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	port, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || port < 1 || port > 65535 {
		return nil, adaptivePortRangeProblem
	}
	if current, err := strconv.ParseInt(strings.TrimSpace(shown), 10, 64); err == nil && current == port {
		return nil, ""
	}
	return &port, ""
}

// adaptiveTimerDraft is the number a form stages for one timer. A field that spells what
// the block already carries stages nothing, so a value BIRD accepted under other bounds
// does not block an edit of the other fields.
func adaptiveTimerDraft(keyword, shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	value, problem := adaptiveTimerRange(keyword, typed)
	if problem != "" {
		return nil, problem
	}
	return &value, ""
}

// adaptiveTimerRange validates a typed timer against BIRD's own bounds: BIRD refuses the
// whole config outside them, so the form does instead of staging a candidate that the
// apply's parse check would reject.
func adaptiveTimerRange(keyword, typed string) (int64, string) {
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil {
		return 0, adaptiveTimerShapeProblem
	}
	switch keyword {
	case "retry":
		if value < 1 || value > 7200 {
			return 0, adaptiveRetryRangeProblem
		}
	case "refresh":
		if value < 1 || value > 86400 {
			return 0, adaptiveRefreshRangeProblem
		}
	case "expire":
		if value < 600 || value > 172800 {
			return 0, adaptiveExpireRangeProblem
		}
	}
	return value, ""
}

// adaptiveExpireProblem refuses a save that stages a timer whose effective pair would
// let the ROA table time out between two updates. Only a save that names refresh or
// expire is checked: an endpoint or retry edit must not be refused for a pair the files
// or an earlier draft already carry.
func adaptiveExpireProblem(change, staged configmap.RPKIServerDraft, server configmap.RPKIServer) string {
	if change.Expire == nil && change.Refresh == nil {
		return ""
	}
	refresh, expire := rpkiIntervalProof(server, combineRPKIServerDrafts(staged, change))
	if !refresh.known || !expire.known || expire.value > refresh.value {
		return ""
	}
	return adaptiveExpireOutlastsRefresh
}

// combineRPKIServerDrafts keeps a staged field the newer change does not name: the form
// can save one writable field while the pending draft already stages another.
func combineRPKIServerDrafts(staged, change configmap.RPKIServerDraft) configmap.RPKIServerDraft {
	if staged.Kind != configmap.ChangeUpdate || change.Kind != configmap.ChangeUpdate {
		return change
	}
	if change.Host == nil {
		change.Host = staged.Host
	}
	if change.Port == nil {
		change.Port = staged.Port
	}
	if change.Retry == nil {
		change.Retry = staged.Retry
	}
	if change.Refresh == nil {
		change.Refresh = staged.Refresh
	}
	if change.Expire == nil {
		change.Expire = staged.Expire
	}
	if change.NewName == nil {
		change.NewName = staged.NewName
	}
	return change
}
