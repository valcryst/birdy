package web

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptiveStaticRoutesPath = "/library/static-routes"

// BIRD spells blackhole and unreachable as drop and reject. The form carries the
// verb, so an edit keeps the spelling the config uses.
const (
	staticRouteDrop   = "drop"
	staticRouteReject = "reject"
)

var errAdaptiveStaticRouteMissing = errors.New("adaptive static route not found")

// adaptiveStaticProtocol is one protocol static block; Problem names why no
// draft may address it.
type adaptiveStaticProtocol struct {
	Name    string
	Family  string
	Table   string
	Problem string
}

type adaptiveStaticRouteRow struct {
	ID             string
	Protocol       string
	Family         string
	Table          string
	Prefix         string
	Action         string
	NextHop        string
	ReadOnlyReason string
	// Pending changes; the route shown is still the one the files declare.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptiveStaticRoutesView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Routes    []adaptiveStaticRouteRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

type adaptiveStaticRouteFormView struct {
	Active         string
	ReadOnly       bool
	Flash          string
	IsNew          bool
	ID             string
	Protocol       string
	Family         string
	Table          string
	Prefix         string
	Action         string
	NextHop        string
	PendingRemoval bool
	// Err means the files cannot be read; Why leaves the page readable.
	Err       string
	Why       string
	CanSave   bool
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	Targets   []adaptiveStaticProtocol
	staged    map[string]configmap.StaticRouteDraft
	existing  map[string]int
}

func (s *Server) handleAdaptiveStaticRoutesList(w http.ResponseWriter, r *http.Request) {
	v := adaptiveStaticRoutesView{Active: "library", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_statics.html", v)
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
	v.CanEdit = err == nil && adaptiveObjectRefusal(state, v.Draft, "static route") == ""
	protocols := adaptiveStaticProtocols(source)
	staged := stagedStaticRouteDrafts(held.Pending)
	projection := configmap.ProjectConfig(source.parsed)
	existing := staticRouteKeyCounts(projection.StaticRoutes)
	var rows []adaptiveStaticRouteRow
	for _, route := range projection.StaticRoutes {
		key := staticRouteDraftKey(route.Protocol, route.Prefix.Value)
		row := adaptiveStaticRouteRow{
			ID:             adaptiveStaticRouteID(route.Protocol, route.Prefix.Value),
			Protocol:       route.Protocol,
			Family:         route.Family,
			Table:          route.Table.Value,
			Prefix:         route.Prefix.Value,
			Action:         route.Action.Value,
			NextHop:        route.NextHop.Value,
			ReadOnlyReason: adaptiveStaticRouteReason(route, protocols, existing[key]),
		}
		if change, changed := staged[key]; changed {
			row.PendingEdit = true
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		rows = append(rows, row)
	}
	v.Routes = pageModelRows(r, rows, &v.Pager)
	render(w, s.log, "adaptive_statics.html", v)
}

func (s *Server) handleAdaptiveStaticRouteForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptiveStaticRouteForm(r.PathValue("id"))
	switch {
	case errors.Is(err, errAdaptiveStaticRouteMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive static route", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_static_form.html", v)
}

// handleAdaptiveStaticRouteSave stages the change as the pending draft; the config
// files and the model stay untouched.
func (s *Server) handleAdaptiveStaticRouteSave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the static routes page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, remoteModelPeerPinChanged, true)
		return
	}
	v, err := s.adaptiveStaticRouteForm(r.PathValue("id"))
	switch {
	case errors.Is(err, errAdaptiveStaticRouteMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive static route", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_static_form.html", v)
		return
	}
	change, unchanged, valid := adaptiveStaticRouteChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_static_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, "The form changed nothing on "+
			v.Prefix+" in "+v.Protocol+"; nothing was saved.", false)
		return
	}
	outcome, err := s.stageAdaptiveStaticRouteChange(r, change, shown)
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.renderAdaptiveStaticRefusal(w, &v, outcome)
		return
	}
	s.flashRedirect(w, r, adaptiveStaticRoutesPath, fmt.Sprintf(
		"Saved a pending change to %s in %s (draft revision %d). Review it under Changes and apply it there.",
		change.Prefix, change.Protocol, outcome.Revision), false)
}

// handleAdaptiveStaticRouteDelete stages the removal of one route statement; the
// protocol block and the file stay.
func (s *Server) handleAdaptiveStaticRouteDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the static routes page")
	if !ok {
		return
	}
	defer finish()
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, remoteModelPeerPinChanged, true)
		return
	}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, "The removal was not staged: "+err.Error(), true)
		return
	}
	target, err := adaptiveStaticRouteIn(source, r.PathValue("id"))
	switch {
	case errors.Is(err, errAdaptiveStaticRouteMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive static route", err)
		return
	}
	prefix := target.Route.Prefix.Value
	if target.Reason != "" {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, "The removal of "+prefix+" was not staged: "+target.Reason, true)
		return
	}
	change := configmap.StaticRouteDraft{Protocol: target.Route.Protocol, Kind: configmap.ChangeDelete, Prefix: prefix}
	outcome, err := s.stageAdaptiveStaticRouteChange(r, change, shown)
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptiveStaticRoutesPath, "The removal of "+prefix+
			" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptiveStaticRoutesPath, fmt.Sprintf("Staged the removal of %s from %s (draft revision %d).",
		prefix, change.Protocol, outcome.Revision), false)
}

func (s *Server) adaptiveStaticRouteForm(id string) (adaptiveStaticRouteFormView, error) {
	v := adaptiveStaticRouteFormView{Active: "library", ReadOnly: s.readOnly,
		IsNew: id == "", ID: id, Action: store.StaticVia, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.staged = stagedStaticRouteDrafts(held.Pending)
	protocols := adaptiveStaticProtocols(source)
	routes := configmap.ProjectConfig(source.parsed).StaticRoutes
	v.existing = staticRouteKeyCounts(routes)
	v.Targets = writableAdaptiveStaticProtocols(protocols)
	if v.IsNew {
		adaptiveStaticRouteCreateForm(&v)
		return v, nil
	}
	return v, adaptiveStaticRouteEditForm(&v, source, protocols, routes)
}

func adaptiveStaticRouteEditForm(v *adaptiveStaticRouteFormView, source adaptiveConfig,
	protocols []adaptiveStaticProtocol, routes []configmap.StaticRoute) error {
	target, err := resolveAdaptiveStaticRoute(v.ID, routes, protocols)
	if err != nil {
		return err
	}
	v.Protocol = target.Route.Protocol
	v.Family, v.Table = target.Protocol.Family, target.Protocol.Table
	v.Prefix = target.Route.Prefix.Value
	v.Action = target.Route.Action.Value
	v.NextHop = target.Route.NextHop.Value
	if change, staged := v.staged[staticRouteDraftKey(v.Protocol, v.Prefix)]; staged {
		if change.Kind == configmap.ChangeDelete {
			v.PendingRemoval = true
		} else {
			if action := adaptiveStaticActionValue(change.Action); action != "" {
				v.Action = action
			}
			v.NextHop = change.NextHop
		}
	}
	if v.Why == "" {
		v.Why = target.Reason
	}
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "static route")
	}
	if v.Why == "" && v.PendingRemoval {
		v.Why = "A pending draft removes this route. Apply or discard that draft under Changes first."
	}
	v.CanSave = v.Why == ""
	return nil
}

func adaptiveStaticRouteCreateForm(v *adaptiveStaticRouteFormView) {
	if v.Why == "" && len(v.Targets) == 0 {
		v.Why = "The config has no protocol static block a draft can address. " +
			"birdy stages routes only inside an existing static protocol; it never creates the protocol."
	}
	if len(v.Targets) != 0 {
		v.Protocol, v.Family, v.Table = v.Targets[0].Name, v.Targets[0].Family, v.Targets[0].Table
	}
	v.CanSave = v.Why == ""
}

// unchanged reports an edit that posts the values the form showed.
func adaptiveStaticRouteChangeFromForm(r *http.Request, v *adaptiveStaticRouteFormView) (change configmap.StaticRouteDraft, unchanged, valid bool) {
	shownAction, shownNextHop := v.Action, v.NextHop
	probe, action, loaded := adaptiveStaticRouteProbeFromForm(r, v)
	if !loaded {
		return change, false, false
	}
	if v.IsNew && v.Errs["protocol"] == "" && len(v.Errs) == 0 {
		adaptiveStaticCreateProblems(v, probe)
	}
	if len(v.Errs) != 0 {
		return change, false, false
	}
	if v.IsNew {
		v.Prefix = probe.Prefix
	}
	kind := configmap.ChangeUpdate
	if v.IsNew {
		kind = configmap.ChangeCreate
	}
	change = configmap.StaticRouteDraft{Protocol: v.Protocol, Kind: kind, Prefix: v.Prefix,
		Action: action, NextHop: probe.NextHop}
	return change, !v.IsNew && v.Action == shownAction && v.NextHop == shownNextHop, true
}

// The probe is the native model, so the form reports the same errors a native
// route form does.
func adaptiveStaticRouteProbeFromForm(r *http.Request, v *adaptiveStaticRouteFormView) (probe store.StaticRoute, action configmap.StaticAction, loaded bool) {
	v.Action = r.FormValue("action")
	v.NextHop = strings.TrimSpace(r.FormValue("nextHop"))
	if v.IsNew {
		v.Protocol = strings.TrimSpace(r.FormValue("protocol"))
		v.Prefix = strings.TrimSpace(r.FormValue("prefix"))
		target, found := adaptiveStaticProtocolByName(v.Targets, v.Protocol)
		if !found {
			v.Errs["protocol"] = "Choose one of the protocol static blocks listed here; birdy does not create a protocol."
		} else {
			v.Family, v.Table = target.Family, target.Table
		}
	}
	probePrefix := v.Prefix
	if !v.IsNew {
		// The prefix is not editable; mask it only for the native next-hop checks.
		prefix, err := netip.ParsePrefix(v.Prefix)
		if err != nil {
			v.Errs["prefix"] = "birdy cannot read this route's prefix."
			return probe, 0, false
		}
		probePrefix = prefix.Masked().String()
	}
	action, ok := adaptiveStaticAction(v.Action)
	if !ok {
		v.Errs["action"] = "Choose via, blackhole, drop, unreachable, reject or prohibit."
		return probe, 0, false
	}
	probe = store.StaticRoute{Prefix: probePrefix, Action: staticProbeAction(action), NextHop: v.NextHop, Enabled: true}
	for field, message := range probe.Validate() {
		v.Errs[field] = message
	}
	return probe, action, true
}

func adaptiveStaticCreateProblems(v *adaptiveStaticRouteFormView, probe store.StaticRoute) {
	key := staticRouteDraftKey(v.Protocol, probe.Prefix)
	if v.existing[key] > 0 {
		if change, staged := v.staged[key]; !staged || change.Kind != configmap.ChangeDelete {
			v.Errs["prefix"] = "Protocol " + v.Protocol + " already declares a route for this prefix. Edit that route instead."
			return
		}
	}
	if change, staged := v.staged[key]; staged && change.Kind == configmap.ChangeCreate {
		v.Errs["prefix"] = "A pending draft already creates this route. Apply or discard it under Changes first."
		return
	}
	if v.Family != "" && v.Family != probe.Family() {
		v.Errs["prefix"] = fmt.Sprintf("Protocol %s carries %s routes; %s is an %s prefix.",
			v.Protocol, v.Family, probe.Prefix, probe.Family())
	}
}

func (s *Server) stageAdaptiveStaticRouteChange(r *http.Request, change configmap.StaticRouteDraft,
	shown string) (adaptiveSaveOutcome, error) {
	return s.saveAdaptiveObjectChange(r, configmap.Draft{StaticRoutes: []configmap.StaticRouteDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeStaticRouteDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveStaticRouteAudit(revision, change) })
}

func (s *Server) renderAdaptiveStaticRefusal(w http.ResponseWriter, v *adaptiveStaticRouteFormView, outcome adaptiveSaveOutcome) {
	v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
	v.CanSave = v.Err == "" && v.Why == ""
	render(w, s.log, "adaptive_static_form.html", v)
}

func adaptiveStaticRouteIn(source adaptiveConfig, id string) (adaptiveStaticRouteTarget, error) {
	return resolveAdaptiveStaticRoute(id,
		configmap.ProjectConfig(source.parsed).StaticRoutes, adaptiveStaticProtocols(source))
}

type adaptiveStaticRouteTarget struct {
	Route    configmap.StaticRoute
	Protocol adaptiveStaticProtocol
	Reason   string
}

func resolveAdaptiveStaticRoute(id string, routes []configmap.StaticRoute,
	protocols []adaptiveStaticProtocol) (adaptiveStaticRouteTarget, error) {
	protocol, prefix, ok := parseAdaptiveStaticRouteID(id)
	if !ok {
		return adaptiveStaticRouteTarget{}, errAdaptiveStaticRouteMissing
	}
	var matches []configmap.StaticRoute
	for _, route := range routes {
		if route.Protocol == protocol && route.Prefix.Value == prefix {
			matches = append(matches, route)
		}
	}
	if len(matches) == 0 {
		return adaptiveStaticRouteTarget{}, errAdaptiveStaticRouteMissing
	}
	target := adaptiveStaticRouteTarget{Route: matches[0]}
	target.Protocol, _ = adaptiveStaticProtocolByName(protocols, protocol)
	target.Reason = adaptiveStaticRouteReason(matches[0], protocols, len(matches))
	return target, nil
}

// adaptiveStaticRouteReason returns why no draft may rewrite or remove the route,
// or "" when one may.
func adaptiveStaticRouteReason(route configmap.StaticRoute, protocols []adaptiveStaticProtocol, sameKey int) string {
	if sameKey > 1 {
		return "The protocol declares this route more than once, so no draft can address it."
	}
	protocol, found := adaptiveStaticProtocolByName(protocols, route.Protocol)
	switch {
	case !found:
		return "The config has no protocol static block named " + route.Protocol + "."
	case protocol.Problem != "":
		return protocol.Problem
	case len(route.Unsupported) != 0:
		return route.Unsupported[0].Reason
	case route.Action.Origin != configmap.OriginLocal:
		return route.Action.Reason
	}
	if _, err := netip.ParsePrefix(route.Prefix.Value); err != nil {
		return "birdy cannot read this route's prefix as an address prefix."
	}
	return ""
}

// adaptiveStaticProtocols maps the configmap projection; a protocol name the
// config declares twice is refused on every entry with it.
func adaptiveStaticProtocols(source adaptiveConfig) []adaptiveStaticProtocol {
	listed := configmap.ProjectStaticProtocols(source.parsed)
	protocols := make([]adaptiveStaticProtocol, 0, len(listed))
	for _, protocol := range listed {
		if protocol.Name == "" {
			// A route id addresses the protocol by name, so an unnamed block cannot be addressed.
			continue
		}
		protocols = append(protocols, adaptiveStaticProtocol{
			Name: protocol.Name, Family: protocol.Family, Table: protocol.Table.Value, Problem: protocol.Problem,
		})
	}
	count := make(map[string]int, len(protocols))
	for _, protocol := range protocols {
		count[protocol.Name]++
	}
	for at := range protocols {
		if count[protocols[at].Name] > 1 {
			protocols[at].Problem = "The config declares protocol static " + protocols[at].Name +
				" more than once, so no draft can address it."
		}
	}
	return protocols
}

func adaptiveStaticProtocolByName(protocols []adaptiveStaticProtocol, name string) (adaptiveStaticProtocol, bool) {
	for _, protocol := range protocols {
		if protocol.Name == name {
			return protocol, true
		}
	}
	return adaptiveStaticProtocol{}, false
}

func writableAdaptiveStaticProtocols(protocols []adaptiveStaticProtocol) []adaptiveStaticProtocol {
	out := make([]adaptiveStaticProtocol, 0, len(protocols))
	for _, protocol := range protocols {
		if protocol.Problem == "" {
			out = append(out, protocol)
		}
	}
	return out
}

// The id is opaque because a prefix carries a slash and a protocol a name.
func adaptiveStaticRouteID(protocol, prefix string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(protocol + "\x00" + prefix))
}

func parseAdaptiveStaticRouteID(id string) (protocol, prefix string, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return "", "", false
	}
	protocol, prefix, found := strings.Cut(string(raw), "\x00")
	if !found || protocol == "" || prefix == "" {
		return "", "", false
	}
	return protocol, prefix, true
}

// staticRouteDraftKey normalizes the prefix for identity; a change still carries
// the prefix as the files write it.
func staticRouteDraftKey(protocol, prefix string) string {
	p, err := netip.ParsePrefix(prefix)
	if err != nil {
		return protocol + "\x00" + prefix
	}
	return protocol + "\x00" + p.Masked().String()
}

func staticRouteKeyCounts(routes []configmap.StaticRoute) map[string]int {
	counts := make(map[string]int, len(routes))
	for _, route := range routes {
		counts[staticRouteDraftKey(route.Protocol, route.Prefix.Value)]++
	}
	return counts
}

func stagedStaticRouteDrafts(pending configmap.Draft) map[string]configmap.StaticRouteDraft {
	staged := make(map[string]configmap.StaticRouteDraft, len(pending.StaticRoutes))
	for _, change := range pending.StaticRoutes {
		staged[staticRouteDraftKey(change.Protocol, change.Prefix)] = change
	}
	return staged
}

func mergeStaticRouteDraft(pending configmap.Draft, change configmap.StaticRouteDraft) configmap.Draft {
	merged := pending
	merged.StaticRoutes = mergeNamedDraft(pending.StaticRoutes, change,
		func(route configmap.StaticRouteDraft) string {
			return staticRouteDraftKey(route.Protocol, route.Prefix)
		},
		combineStaticRouteDrafts)
	return merged
}

// combineStaticRouteDrafts keeps the net effect on the files. A create after a
// delete updates the route the files still declare, so it keeps that route's
// prefix as written.
func combineStaticRouteDrafts(staged, change configmap.StaticRouteDraft) configmap.StaticRouteDraft {
	switch {
	case staged.Kind == configmap.ChangeCreate && change.Kind == configmap.ChangeUpdate:
		change.Kind = configmap.ChangeCreate
	case staged.Kind == configmap.ChangeDelete && change.Kind == configmap.ChangeCreate:
		change.Kind = configmap.ChangeUpdate
		change.Prefix = staged.Prefix
	}
	return change
}

func adaptiveStaticRouteAudit(revision int64, change configmap.StaticRouteDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: static route %s in %s",
		revision, change.Prefix, change.Protocol)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		return message + " created"
	}
	return message + " updated"
}

func adaptiveStaticAction(value string) (configmap.StaticAction, bool) {
	switch value {
	case store.StaticVia:
		return configmap.StaticRouteVia, true
	case store.OriginateBlackhole:
		return configmap.StaticRouteBlackhole, true
	case staticRouteDrop:
		return configmap.StaticRouteDrop, true
	case store.OriginateUnreachable:
		return configmap.StaticRouteUnreachable, true
	case staticRouteReject:
		return configmap.StaticRouteReject, true
	case store.OriginateProhibit:
		return configmap.StaticRouteProhibit, true
	}
	return 0, false
}

func adaptiveStaticActionValue(action configmap.StaticAction) string {
	switch action {
	case configmap.StaticRouteVia:
		return store.StaticVia
	case configmap.StaticRouteBlackhole:
		return store.OriginateBlackhole
	case configmap.StaticRouteDrop:
		return staticRouteDrop
	case configmap.StaticRouteUnreachable:
		return store.OriginateUnreachable
	case configmap.StaticRouteReject:
		return staticRouteReject
	case configmap.StaticRouteProhibit:
		return store.OriginateProhibit
	}
	return ""
}

// staticProbeAction maps a modelled verb to the native action with the same
// decision. The native validator predates BIRD's aliases and knows only the
// canonical four.
func staticProbeAction(action configmap.StaticAction) string {
	switch action {
	case configmap.StaticRouteVia:
		return store.StaticVia
	case configmap.StaticRouteBlackhole, configmap.StaticRouteDrop:
		return store.OriginateBlackhole
	case configmap.StaticRouteUnreachable, configmap.StaticRouteReject:
		return store.OriginateUnreachable
	case configmap.StaticRouteProhibit:
		return store.OriginateProhibit
	}
	return ""
}
