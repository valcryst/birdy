package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptiveRPKIPath = "/rpki"

// unnamedRPKISegment addresses a protocol rpki that states no name. BIRD accepts such a
// block and every config birdy ships declares one, so the page has to reach it; a block
// named "unnamed" is matched by its name first.
const unnamedRPKISegment = "unnamed"

const (
	adaptiveRPKIPendingRemoval = "A pending draft removes this protocol rpki. " +
		"Apply or discard that draft under Changes first."
)

// errAdaptiveRPKIServerMissing is a block the config files do not declare, or one no draft
// can address; the page answers 404 like it does for a name the model does not hold.
var errAdaptiveRPKIServerMissing = errors.New("adaptive rpki server not found")

type adaptiveRPKIRow struct {
	Name     string
	Segment  string
	Display  string
	Subject  string
	Remote   string
	Retry    string
	Refresh  string
	Expire   string
	Channels string
	// Live is the protocol BIRD runs for this block and Feed what that session says
	// about its data; both stay empty when the last poll named no protocol for the
	// block, so the page draws no reading rather than an old one.
	Live protoRow
	Feed rpkiFeedRow
	// EditRefusal names what keeps one row read-only: an address no draft can single
	// out.
	EditRefusal string
	// DeleteConfirm is the confirmation a removal asks for; empty when the row offers
	// none because the block is already pending removal.
	DeleteConfirm string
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
	// Policies are the filters and functions the files tie to a ROA check.
	Policies  []adaptiveRPKIPolicyRow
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
	Where    string
	Origin   string
	Editable bool
	// stated and staged are what the form was filled from; the template has no use for
	// them.
	stated configmap.ModelValue
	staged *int64
}

// adaptiveRPKIChannel is one roa4/roa6 statement of the block: the table the channel
// fills and where that binding is written. The channel itself stays as the files write
// it, so the row has no input of its own.
type adaptiveRPKIChannel struct {
	Family string
	Table  string
	Where  string
	Note   string
}

type adaptiveRPKIFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// IsNew marks the form that stages a new protocol rpki block: its name, endpoint,
	// timers and ROA channels are choices of this form, and it writes no table and no
	// filter of its own.
	IsNew bool
	// Name is the draft name: empty for a block the config does not name. Segment is
	// the path segment its form posts back to.
	Name    string
	Segment string
	Display string
	Title   string

	// NameInput is the value of the name field; NameEditable is true only for a block
	// the files leave unnamed. NameOrigin explains what an empty field does.
	NameInput    string
	NameOrigin   string
	NameEditable bool

	Host         string
	HostWhere    string
	HostOrigin   string
	HostEditable bool
	Port         string
	PortWhere    string
	PortOrigin   string
	PortEditable bool
	Timers       []adaptiveRPKITimerField

	// ROAChannels are the roa4/roa6 statements the block carries, each with the table
	// it fills. No draft rewrites a channel, so they stay read-only; Unsupported holds
	// the rest of what the model cannot carry.
	ROAChannels []adaptiveRPKIChannel
	Unsupported []adaptiveConstruct

	// ROA4Choices and ROA6Choices are the declared tables a new block may bind, one
	// name per declaration. ROATableProblems names a declaration birdy will not
	// offer, and ROA4Table/ROA6Table are what the form has selected so far.
	ROA4Choices      []string
	ROA6Choices      []string
	ROA4Table        string
	ROA6Table        string
	ROATableProblems []string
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
	rtr := s.poller.RPKIState()
	liveNames := adaptiveRPKILiveNames(servers, rtr.Protocols)
	live, feeds := rpkiLiveRows(rtr.Protocols), feedRows(rtr.Feeds, time.Now())
	staged := stagedRPKIServers(held.Pending)
	feedsLeft := adaptiveRPKIFeedCount(servers, staged)
	var rows []adaptiveRPKIRow
	for _, server := range servers {
		birdName := adaptiveRPKIBirdName(server, liveNames)
		row := adaptiveRPKIRowOf(server, staged[server.Name], birdName)
		row.Live, row.Feed = live[birdName], feeds[birdName]
		row.EditRefusal = adaptiveRPKIAddressProblem(servers, server)
		if !row.PendingRemoval {
			row.DeleteConfirm = adaptiveRPKIRemovalConfirm(server.Name, feedsLeft <= 1)
		}
		rows = append(rows, row)
	}
	v.Servers = pageModelRows(r, rows, &v.Pager)
	v.Policies = adaptiveRPKIPolicyRows(source, held.Pending)
	render(w, s.log, "adaptive_rpki.html", v)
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

// handleAdaptiveRPKISave stages a changed RTR endpoint as the pending draft, or a
// new block when the form names none. It writes no config file and no model row.
func (s *Server) handleAdaptiveRPKISave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the RPKI page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still names
	// its target, so the local file must not take the change.
	if s.refuseRemotePinOnLocalSelection(w, r, adaptiveRPKIPath) {
		return
	}
	if r.PathValue("name") == "" {
		s.saveAdaptiveRPKICreate(w, r, shown)
		return
	}
	s.saveAdaptiveRPKIEdit(w, r, shown)
}

func (s *Server) saveAdaptiveRPKIEdit(w http.ResponseWriter, r *http.Request, shown string) {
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
		s.flashRedirect(w, r, adaptiveRPKIPath, "The form changed nothing on "+v.Title+"; nothing was saved.", false)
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
	subject := v.Title
	if change.NewName != nil {
		subject = *change.NewName
	}
	s.flashRedirect(w, r, adaptiveRPKIPath, fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		subject, outcome.Revision), false)
}

// adaptiveRPKIForm reads the files once and builds the page of one block. A block the
// files do not declare is errAdaptiveRPKIServerMissing; everything else that stops an
// edit is a sentence on the page, so the form still shows what it read.
func (s *Server) adaptiveRPKIForm(segment string) (adaptiveRPKIFormView, error) {
	v := adaptiveRPKIFormShell(segment, s.readOnly)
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
	birdName := adaptiveRPKILiveNames(servers, s.poller.RPKIState().Protocols)[server.Span.String()]
	adaptiveRPKIFormServer(&v, server, birdName, source.parsed)
	adaptiveRPKIFormDraft(s, &v, source, server)
	return v, nil
}

// adaptiveRPKIFormShell is the page before the files are read. The segment names the
// block a caller asked for, not the name BIRD gave an unnamed one.
func adaptiveRPKIFormShell(segment string, readOnly bool) adaptiveRPKIFormView {
	display, title := adaptiveRPKIUnnamedName, adaptiveRPKISubject("", "")
	if segment != unnamedRPKISegment {
		display, title = segment, segment
	}
	return adaptiveRPKIFormView{Active: "rpki", ReadOnly: readOnly, Segment: segment, Display: display, Title: title,
		Errs: map[string]string{}}
}

func adaptiveRPKIFormServer(v *adaptiveRPKIFormView, server configmap.RPKIServer, birdName string,
	parsed *birdcfg.ParsedConfig) {
	v.Name = server.Name
	v.Display = adaptiveRPKIDisplayName(server.Name, birdName)
	v.Title = adaptiveRPKISubject(server.Name, birdName)
	v.server = server
	channels, _ := rpkiROAChannels(server.Unsupported)
	v.ROAChannels = adaptiveRPKIChannelsOf(channels, server, parsed)
}

// adaptiveRPKIFormDraft fills what the pending draft and the files let the form show
// and edit. A draft that cannot be read leaves the reason on the page.
func adaptiveRPKIFormDraft(s *Server, v *adaptiveRPKIFormView, source adaptiveConfig,
	server configmap.RPKIServer) {
	pending, _ := s.adaptiveRPKIFormDraftState(source, v)
	staged := stagedRPKIServers(pending)[server.Name]
	stagedFields := pendingRPKIFields(staged)
	v.stagedServer = staged
	if stagedFields.NewName != nil {
		v.Display = *stagedFields.NewName
		v.NameInput = *stagedFields.NewName
	}
	v.NameOrigin = adaptiveRPKINameOrigin(server.Name, stagedFields.NewName)
	hostEditable := adaptiveRPKIHostValue(v, server, stagedFields)
	portEditable := adaptiveRPKIPortValue(v, server, stagedFields)
	v.Timers = adaptiveRPKITimerFields(server, stagedFields)
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "RTR server")
	}
	if v.Why == "" && staged.Kind == configmap.ChangeDelete {
		v.Why = adaptiveRPKIPendingRemoval
	}
	v.CanSave = v.Why == ""
	v.NameEditable = v.CanSave && server.Name == ""
	v.HostEditable = v.CanSave && hostEditable
	v.PortEditable = v.CanSave && portEditable
	for at := range v.Timers {
		v.Timers[at].Editable = v.CanSave && v.Timers[at].Editable
	}
	v.Unsupported = adaptiveRPKIUnsupported(server, v.NameEditable)
}

// adaptiveRPKIUnsupported lists what the model cannot carry. A block whose protocol
// states no name is not one of them while the form offers the name field: that field
// is the answer to it, and the list would only repeat the warning.
func adaptiveRPKIUnsupported(server configmap.RPKIServer, nameEditable bool) []adaptiveConstruct {
	_, rest := rpkiROAChannels(server.Unsupported)
	kept := make([]configmap.UnsupportedConstruct, 0, len(rest))
	for _, construct := range rest {
		if nameEditable && construct.AnonymousProtocol() {
			continue
		}
		kept = append(kept, construct)
	}
	return adaptiveConstructsOf(kept)
}

// adaptiveRPKIChannelsOf reads the ROA channels of one block. A channel that states no
// table fills the first table of its family the config declares: BIRD keeps that
// declaration as its default of the type, so a filter reads the same name without the
// block ever spelling it.
func adaptiveRPKIChannelsOf(constructs []configmap.UnsupportedConstruct, server configmap.RPKIServer,
	parsed *birdcfg.ParsedConfig) []adaptiveRPKIChannel {
	defaults := declaredROATables(parsed)
	channels := make([]adaptiveRPKIChannel, 0, len(constructs))
	for _, construct := range constructs {
		channel := adaptiveRPKIChannel{Family: construct.Keyword, Where: construct.Span.String()}
		if stated := rpkiChannelTable(server, construct.Keyword); stated.Origin != 0 {
			channel.Table, channel.Where = stated.Value, stated.Span.String()
		} else {
			channel.Table = defaults[construct.Keyword]
			channel.Note = rpkiDefaultChannelNote(construct.Keyword, channel.Table)
		}
		channels = append(channels, channel)
	}
	return channels
}

func rpkiChannelTable(server configmap.RPKIServer, family string) configmap.ModelValue {
	if family == "roa6" {
		return server.ROA6
	}
	return server.ROA4
}

// declaredROATables names the table each family is declared with first. BIRD keeps the
// first declaration of a type as that type's default, which is what a channel without a
// table statement fills.
func declaredROATables(parsed *birdcfg.ParsedConfig) map[string]string {
	defaults := make(map[string]string, 2)
	for _, declaration := range configmap.TableDeclarations(parsed) {
		if declaration.Family != "roa4" && declaration.Family != "roa6" {
			continue
		}
		if _, held := defaults[declaration.Family]; !held {
			defaults[declaration.Family] = declaration.Name
		}
	}
	return defaults
}

func rpkiDefaultChannelNote(family, table string) string {
	if table == "" {
		return "The channel names no table and the config declares no " + family +
			" table, so BIRD has no table to fill from it."
	}
	return "The channel names no table, so BIRD fills the first " + family +
		" table the config declares."
}

// adaptiveRPKIFormDraftState puts the pending draft on the form and returns what it
// stages, so a page names the draft view it was rendered against. A draft that
// cannot be read leaves Why set and reports false: no save may run on a guess.
func (s *Server) adaptiveRPKIFormDraftState(source adaptiveConfig, v *adaptiveRPKIFormView) (configmap.Draft, bool) {
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	return held.Pending, err == nil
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

// adaptiveRPKIServerSegment is the path segment a block's pages use; an empty segment
// addresses nothing.
func adaptiveRPKIServerSegment(name string) string {
	if name == "" {
		return unnamedRPKISegment
	}
	return name
}

// adaptiveRPKIRowOf is one block as the list shows it. Values read as the files write
// them; what the block does not state is BIRD's default rather than a zero. birdName
// is the name BIRD was observed running an unnamed block under, empty when unverified.
func adaptiveRPKIRowOf(server configmap.RPKIServer, staged configmap.RPKIServerDraft, birdName string) adaptiveRPKIRow {
	display := adaptiveRPKIDisplayName(server.Name, birdName)
	subject := adaptiveRPKISubject(server.Name, birdName)
	if staged.Kind == configmap.ChangeUpdate && staged.NewName != nil {
		display, subject = *staged.NewName, *staged.NewName
	}
	row := adaptiveRPKIRow{
		Name:     server.Name,
		Segment:  adaptiveRPKIServerSegment(server.Name),
		Display:  display,
		Subject:  subject,
		Remote:   adaptiveRPKIRemoteText(server),
		Retry:    adaptiveRPKITimerText(server.Retry),
		Refresh:  adaptiveRPKITimerText(server.Refresh),
		Expire:   adaptiveRPKITimerText(server.Expire),
		Channels: rpkiChannelText(server),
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

// adaptiveRPKIAudit names what a save staged. An unnamed block stays readable as the
// subject, and an added name or a new channel appears in the row the operator reads.
func adaptiveRPKIAudit(revision int64, change configmap.RPKIServerDraft) string {
	subject := change.Name
	if subject == "" {
		subject = "unnamed"
	}
	message := fmt.Sprintf("saved pending config draft revision %d: rpki server %s", revision, subject)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		message += " created"
		for _, binding := range []struct {
			family string
			table  *string
		}{{"roa4", change.ROA4Table}, {"roa6", change.ROA6Table}} {
			if binding.table != nil {
				message += " " + binding.family + " " + *binding.table
			}
		}
	}
	if change.NewName != nil {
		message += " named " + *change.NewName
	}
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
