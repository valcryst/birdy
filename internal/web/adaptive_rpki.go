package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptiveRPKIPath = "/rpki"

// unnamedRPKISegment addresses a protocol rpki that states no name. BIRD accepts such a
// block and every config birdy ships declares one, so the page has to reach it; a block
// named "unnamed" is matched by its name first.
const unnamedRPKISegment = "unnamed"

const (
	// adaptiveRPKICreateRefusal answers the native create path in adaptive mode. The
	// updater builds no protocol block, so a form here would promise a save it must
	// refuse.
	adaptiveRPKICreateRefusal = "birdy's config updater does not add a protocol rpki block: the ROA channels " +
		"it binds and the file it would go into are not part of birdy's model. Add the block to the config file by " +
		"hand; it then shows up here, and editing an existing block works."

	// adaptiveRPKIRemovalRefusal answers the removal path in adaptive mode. The config
	// updater removes the block as a whole and birdy cannot read which ROA table a filter
	// checks, so a staged removal could leave every roa_check answering unknown.
	adaptiveRPKIRemovalRefusal = "birdy does not stage the removal of a protocol rpki block: the block leaves " +
		"the config with the ROA channels it binds, and birdy cannot see which filter checks which ROA table, so " +
		"the config could keep parsing while every roa_check answered unknown. Remove the block from the config " +
		"files by hand if that is what you want."

	adaptiveRPKIPendingRemoval = "A pending draft removes this protocol rpki. " +
		"Apply or discard that draft under Changes first."
)

// errAdaptiveRPKIServerMissing is a block the config files do not declare, or one no draft
// can address; the page answers 404 like it does for a name the model does not hold.
var errAdaptiveRPKIServerMissing = errors.New("adaptive rpki server not found")

type adaptiveRPKIRow struct {
	Name    string
	Segment string
	// Display is the name as the page writes it: an unnamed block has no name of its
	// own, and an empty cell would read like a missing row.
	Display  string
	Remote   string
	Retry    string
	Refresh  string
	Expire   string
	Channels string
	Where    string
	// EditRefusal names what keeps one row read-only: an address no draft can single
	// out.
	EditRefusal string
	// PendingEdit and PendingRemoval mark what a pending draft stages; the files still
	// declare the block as it stands.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptiveRPKIView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Servers   []adaptiveRPKIRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

// adaptiveRPKITimerField is one of the three RTR timers. Input is both the form field's
// name and the statement keyword the updater rewrites.
type adaptiveRPKITimerField struct {
	Keyword  string
	Label    string
	Input    string
	Value    string
	Origin   string
	Editable bool
	// stated and staged are what the form was filled from; the template has no use for
	// them.
	stated configmap.ModelValue
	staged *int64
}

type adaptiveRPKIFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// Name is the draft name: empty for a block the config does not name. Segment is
	// the path segment its form posts back to.
	Name    string
	Segment string
	Display string
	Where   string

	Host         string
	HostOrigin   string
	HostEditable bool
	Port         string
	PortOrigin   string
	PortEditable bool
	Timers       []adaptiveRPKITimerField

	// ROAChannels are the roa4/roa6 statements the block binds. birdy renders its own
	// ROA tables, so they stay read-only; Unsupported holds the rest of what the model
	// cannot carry.
	ROAChannels []adaptiveConstruct
	Unsupported []adaptiveConstruct
	// Err stops the form because the files cannot be read; Why is a refusal that leaves
	// the page readable.
	Err       string
	Why       string
	CanSave   bool
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	// server and stagedServer are what a save merges before it checks the
	// refresh/expire pair the draft would leave in the block.
	server       configmap.RPKIServer
	stagedServer configmap.RPKIServerDraft
}

func (s *Server) handleAdaptiveRPKIList(w http.ResponseWriter, r *http.Request) {
	v := adaptiveRPKIView{Active: "rpki", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_rpki.html", v)
		return
	}
	state := adaptiveAuthorship(source)
	v.Ownership = state.String()
	held, draftErr := s.readAdaptiveObjectDraft(source)
	if draftErr != nil {
		v.DraftErr = draftErr.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.CanEdit = draftErr == nil && adaptiveObjectRefusal(state, v.Draft, "RTR server") == ""
	servers := configmap.ProjectConfig(source.parsed).RPKIServers
	staged := stagedRPKIServers(held.Pending)
	var rows []adaptiveRPKIRow
	for _, server := range servers {
		row := adaptiveRPKIRowOf(server, staged[server.Name])
		row.EditRefusal = adaptiveRPKIAddressProblem(servers, server)
		rows = append(rows, row)
	}
	v.Servers = pageModelRows(r, rows, &v.Pager)
	render(w, s.log, "adaptive_rpki.html", v)
}

// handleAdaptiveRPKICreate answers the native create path: adaptive mode renders no form
// there, and the refusal names why the updater cannot build the block.
func (s *Server) handleAdaptiveRPKICreate(w http.ResponseWriter, r *http.Request) {
	s.flashRedirect(w, r, adaptiveRPKIPath, adaptiveRPKICreateRefusal, true)
}

func (s *Server) handleAdaptiveRPKIForm(w http.ResponseWriter, r *http.Request) {
	v, ok := s.adaptiveRPKIFormEntity(w, r)
	if !ok {
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_rpki_form.html", v)
}

// adaptiveRPKIFormEntity resolves the {name} segment of a block's page and writes the
// response itself when the handler must stop: a 404 for a block the files do not
// declare, a logged 500 otherwise. It is the file-backed counterpart of namedEntity.
func (s *Server) adaptiveRPKIFormEntity(w http.ResponseWriter, r *http.Request) (adaptiveRPKIFormView, bool) {
	v, err := s.adaptiveRPKIForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptiveRPKIServerMissing):
		http.NotFound(w, r)
	case err != nil:
		s.serverError(w, "read the adaptive RTR server", err)
	default:
		return v, true
	}
	return v, false
}

// handleAdaptiveRPKISave stages a changed RTR endpoint as the pending draft. It writes
// no config file and no model row.
func (s *Server) handleAdaptiveRPKISave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the RPKI page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still names
	// its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveRPKIPath, remoteModelPeerPinChanged, true)
		return
	}
	v, ok := s.adaptiveRPKIFormEntity(w, r)
	if !ok {
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_rpki_form.html", v)
		return
	}
	change, unchanged, valid := adaptiveRPKIChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_rpki_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptiveRPKIPath, "The form changed nothing on "+v.Display+"; nothing was saved.", false)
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
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		v.Display, outcome.Revision), false)
}

// handleAdaptiveRPKIDelete answers the adaptive removal path. birdy cannot prove which
// ROA table a filter checks, so it stages no removal here; the native path keeps the
// model row delete, which the config files of this mode never read.
func (s *Server) handleAdaptiveRPKIDelete(w http.ResponseWriter, r *http.Request) {
	s.flashRedirect(w, r, adaptiveRPKIPath, adaptiveRPKIRemovalRefusal, true)
}

// adaptiveRPKIForm reads the files once and builds the page of one block. A block the
// files do not declare is errAdaptiveRPKIServerMissing; everything else that stops an
// edit is a sentence on the page, so the form still shows what it read.
func (s *Server) adaptiveRPKIForm(segment string) (adaptiveRPKIFormView, error) {
	v := adaptiveRPKIFormView{Active: "rpki", ReadOnly: s.readOnly, Segment: segment, Display: segment,
		Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	servers := configmap.ProjectConfig(source.parsed).RPKIServers
	server, found, problem := adaptiveRPKIServerBySegment(servers, segment)
	switch {
	case problem != "":
		v.Why = problem
		return v, nil
	case !found:
		return v, errAdaptiveRPKIServerMissing
	}
	v.Name, v.Where = server.Name, server.Span.String()
	v.server = server
	channels, rest := rpkiROAChannels(server.Unsupported)
	v.ROAChannels, v.Unsupported = adaptiveConstructsOf(channels), adaptiveConstructsOf(rest)
	held, draftErr := s.readAdaptiveObjectDraft(source)
	if draftErr != nil {
		v.Why = "The pending config draft cannot be read: " + draftErr.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	staged := stagedRPKIServers(held.Pending)[server.Name]
	stagedFields := pendingRPKIFields(staged)
	v.stagedServer = staged
	hostEditable := adaptiveRPKIHostValue(&v, server, stagedFields)
	portEditable := adaptiveRPKIPortValue(&v, server, stagedFields)
	v.Timers = adaptiveRPKITimerFields(server, stagedFields)
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "RTR server")
	}
	if v.Why == "" && staged.Kind == configmap.ChangeDelete {
		v.Why = adaptiveRPKIPendingRemoval
	}
	v.CanSave = v.Why == ""
	v.HostEditable = v.CanSave && hostEditable
	v.PortEditable = v.CanSave && portEditable
	for at := range v.Timers {
		v.Timers[at].Editable = v.CanSave && v.Timers[at].Editable
	}
	return v, nil
}

// adaptiveRPKIServerBySegment resolves the path segment of a block's page. A duplicated
// name, or an unnamed block beside another one, is not found under any draft name: the
// updater refuses it and the page says so first.
func adaptiveRPKIServerBySegment(servers []configmap.RPKIServer, segment string) (configmap.RPKIServer, bool, string) {
	var matches []configmap.RPKIServer
	for _, server := range servers {
		if server.Name == segment {
			matches = append(matches, server)
		}
	}
	if len(matches) == 0 && segment == unnamedRPKISegment {
		for _, server := range servers {
			if server.Name == "" {
				matches = append(matches, server)
			}
		}
	}
	switch len(matches) {
	case 0:
		return configmap.RPKIServer{}, false, ""
	case 1:
		return matches[0], true, adaptiveRPKIAddressProblem(servers, matches[0])
	}
	return configmap.RPKIServer{}, false, adaptiveRPKIAddressProblem(servers, matches[0])
}

// adaptiveRPKIAddressProblem names what keeps a draft from addressing one block, or
// returns an empty string when its name is unique in the config.
func adaptiveRPKIAddressProblem(servers []configmap.RPKIServer, server configmap.RPKIServer) string {
	if server.Name != "" {
		if rpkiServersNamed(servers, server.Name) > 1 {
			return "The config declares " + server.Name + " more than once, so no draft can address it."
		}
		return ""
	}
	if len(servers) > 1 {
		return "The config declares more than one protocol rpki, so no draft can single out the unnamed block." +
			" Give every block a name in the config files."
	}
	return ""
}

func rpkiServersNamed(servers []configmap.RPKIServer, name string) int {
	count := 0
	for _, server := range servers {
		if server.Name == name {
			count++
		}
	}
	return count
}

// adaptiveRPKIDisplayName is the block as the page writes it. BIRD prints no name for an
// unnamed protocol, and an empty cell would read like a missing row.
func adaptiveRPKIDisplayName(name string) string {
	if name == "" {
		return "unnamed"
	}
	return name
}

// adaptiveRPKIServerSegment is the path segment a block's pages use; an empty segment
// addresses nothing.
func adaptiveRPKIServerSegment(name string) string {
	if name == "" {
		return unnamedRPKISegment
	}
	return name
}

// adaptiveRPKIRowOf is one block as the list shows it. Values read as the files write
// them; what the block does not state is BIRD's default rather than a zero.
func adaptiveRPKIRowOf(server configmap.RPKIServer, staged configmap.RPKIServerDraft) adaptiveRPKIRow {
	row := adaptiveRPKIRow{
		Name:     server.Name,
		Segment:  adaptiveRPKIServerSegment(server.Name),
		Display:  adaptiveRPKIDisplayName(server.Name),
		Remote:   adaptiveRPKIRemoteText(server),
		Retry:    adaptiveRPKITimerText(server.Retry),
		Refresh:  adaptiveRPKITimerText(server.Refresh),
		Expire:   adaptiveRPKITimerText(server.Expire),
		Channels: rpkiChannelText(server),
		Where:    server.Span.String(),
	}
	if staged.Kind != 0 {
		row.PendingEdit = staged.Kind == configmap.ChangeUpdate
		row.PendingRemoval = staged.Kind == configmap.ChangeDelete
	}
	return row
}

// adaptiveRPKIRemoteText renders the endpoint an operator dials, with the port BIRD
// assumes when the statement names none.
func adaptiveRPKIRemoteText(server configmap.RPKIServer) string {
	if server.Host.Origin == 0 {
		return ""
	}
	if port, err := strconv.Atoi(server.Port.Value); err == nil {
		return rtrEndpoint(server.Host.Value, port)
	}
	return server.Host.Value + " (port " + strconv.Itoa(defaultRTRPort("")) + ")"
}

// adaptiveRPKITimerText is a timer the block states, or nothing when BIRD's default
// stands.
func adaptiveRPKITimerText(value configmap.ModelValue) string {
	if value.Origin == 0 {
		return ""
	}
	return value.Value + "s"
}

// rpkiChannelText names the ROA channels a block binds. The projection keeps those
// statements as unsupported constructs, and their table name is not part of the model.
func rpkiChannelText(server configmap.RPKIServer) string {
	channels, _ := rpkiROAChannels(server.Unsupported)
	keywords := make([]string, 0, len(channels))
	for _, channel := range channels {
		keywords = append(keywords, channel.Keyword)
	}
	return strings.Join(keywords, ", ")
}

// rpkiROAChannels splits a block's listed statements into the ROA channels it binds and
// everything else the model cannot carry.
func rpkiROAChannels(constructs []configmap.UnsupportedConstruct) (channels, rest []configmap.UnsupportedConstruct) {
	for _, construct := range constructs {
		if construct.Keyword == "roa4" || construct.Keyword == "roa6" {
			channels = append(channels, construct)
			continue
		}
		rest = append(rest, construct)
	}
	return channels, rest
}

// stagedRPKIServers indexes what the pending draft stages, keyed by the block's draft
// name.
func stagedRPKIServers(pending configmap.Draft) map[string]configmap.RPKIServerDraft {
	staged := make(map[string]configmap.RPKIServerDraft, len(pending.RPKIServers))
	for _, server := range pending.RPKIServers {
		staged[server.Name] = server
	}
	return staged
}

func mergeRPKIDraft(pending configmap.Draft, change configmap.RPKIServerDraft) configmap.Draft {
	merged := pending
	merged.RPKIServers = mergeNamedDraft(pending.RPKIServers, change,
		func(server configmap.RPKIServerDraft) string { return server.Name }, combineRPKIServerDrafts)
	return merged
}

// adaptiveRPKIAudit names what a save staged. The display name keeps an unnamed block
// readable as the subject of the event.
func adaptiveRPKIAudit(revision int64, change configmap.RPKIServerDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: rpki server %s",
		revision, adaptiveRPKIDisplayName(change.Name))
	if change.Host != nil {
		message += " remote " + *change.Host
	}
	if change.Port != nil {
		message += " port " + strconv.FormatInt(*change.Port, 10)
	}
	if change.Retry != nil {
		message += fmt.Sprintf(" retry %d", *change.Retry)
	}
	if change.Refresh != nil {
		message += fmt.Sprintf(" refresh %d", *change.Refresh)
	}
	if change.Expire != nil {
		message += fmt.Sprintf(" expire %d", *change.Expire)
	}
	return message
}
