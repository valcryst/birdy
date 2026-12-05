package web

import (
	"maps"
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
)

const (
	rpkiPolicyKindFilter   = "filter"
	rpkiPolicyKindFunction = "function"
)

// adaptiveRPKIPeerUse is one peer whose import channel carries a filter. Staged
// marks the assignment the pending draft holds, not the files.
type adaptiveRPKIPeerUse struct {
	Name   string
	Staged bool
}

// adaptiveRPKIPolicyRow is one filter or function the config ties to a ROA check.
// Checks names the tables the code proves, never what a branch does with them.
type adaptiveRPKIPolicyRow struct {
	Name   string
	Kind   string
	Checks string
	// Via names the functions on the call path that hold the roa_check themselves.
	Via      []string
	Peers    []adaptiveRPKIPeerUse
	CalledBy []string
	Problem  string
	// PendingRemoval marks a filter the pending draft takes out of the files.
	PendingRemoval bool
}

type rpkiCodeObject struct {
	name string
	kind string
	node *birdcfg.Node
}

// rpkiCodeEvidence is what one filter or function proves about itself: the ROA
// tables its code reaches and the declared functions it actually calls.
type rpkiCodeEvidence struct {
	tables          map[string]bool
	functions       map[string]bool
	tableUnresolved bool
	ambiguousCalls  map[string]bool
}

// adaptiveRPKIPolicyRows lists the filters and functions the config declares
// around roa_check. It follows calls whose callee is a function the same config
// declares; a name alone proves nothing.
func adaptiveRPKIPolicyRows(source adaptiveConfig, pending configmap.Draft) []adaptiveRPKIPolicyRow {
	objects := rpkiCodeObjects(source.parsed)
	functions := rpkiFunctionsByName(objects)
	evidence := make(map[*birdcfg.Node]rpkiCodeEvidence, len(objects))
	for _, object := range objects {
		evidence[object.node] = rpkiEvidenceOf(object, functions)
	}
	imports := rpkiImportUsers(source.parsed, pending)
	included := rpkiIncludedObjects(objects, evidence, imports)
	rows := make([]adaptiveRPKIPolicyRow, 0, len(included))
	for _, object := range included {
		rows = append(rows, rpkiPolicyRowOf(object, included, objects, evidence, imports, pending))
	}
	return rows
}

func rpkiCodeObjects(parsed *birdcfg.ParsedConfig) []rpkiCodeObject {
	var objects []rpkiCodeObject
	for _, file := range parsed.Files {
		for _, node := range file.Nodes {
			switch node.Kind {
			case birdcfg.NodeFilter:
				if name := rpkiObjectName(node); name != "" {
					objects = append(objects, rpkiCodeObject{name: name, kind: rpkiPolicyKindFilter, node: node})
				}
			case birdcfg.NodeFunction:
				if name := rpkiObjectName(node); name != "" {
					objects = append(objects, rpkiCodeObject{name: name, kind: rpkiPolicyKindFunction, node: node})
				}
			}
		}
	}
	return objects
}

func rpkiObjectName(node *birdcfg.Node) string {
	if len(node.Head) < 2 {
		return ""
	}
	return node.Head[1].Text
}

func rpkiFunctionsByName(objects []rpkiCodeObject) map[string][]*birdcfg.Node {
	functions := make(map[string][]*birdcfg.Node)
	for _, object := range objects {
		if object.kind == rpkiPolicyKindFunction {
			functions[object.name] = append(functions[object.name], object.node)
		}
	}
	return functions
}

func rpkiIncludedObjects(objects []rpkiCodeObject, evidence map[*birdcfg.Node]rpkiCodeEvidence,
	imports map[string][]adaptiveRPKIPeerUse) []rpkiCodeObject {
	var included []rpkiCodeObject
	for _, object := range objects {
		ev := evidence[object.node]
		used := object.kind == rpkiPolicyKindFilter && len(imports[object.name]) > 0
		if len(ev.tables) > 0 || ev.tableUnresolved || used {
			included = append(included, object)
		}
	}
	return included
}

func rpkiPolicyRowOf(object rpkiCodeObject, included, objects []rpkiCodeObject,
	evidence map[*birdcfg.Node]rpkiCodeEvidence, imports map[string][]adaptiveRPKIPeerUse,
	pending configmap.Draft) adaptiveRPKIPolicyRow {
	ev := evidence[object.node]
	row := adaptiveRPKIPolicyRow{
		Name:    object.name,
		Kind:    object.kind,
		Checks:  rpkiChecksText(ev),
		Via:     rpkiViaFunctions(object, objects, evidence),
		Problem: rpkiObjectProblem(object, objects, ev),
	}
	if object.kind == rpkiPolicyKindFilter {
		row.Peers = imports[object.name]
		row.PendingRemoval = stagedPolicies(pending)[object.name].Kind == configmap.ChangeDelete
		return row
	}
	row.Peers = rpkiFunctionPeers(object.name, included, evidence, imports)
	row.CalledBy = rpkiFunctionCallers(object.name, included, evidence)
	return row
}

func rpkiChecksText(ev rpkiCodeEvidence) string {
	tables := slices.Sorted(maps.Keys(ev.tables))
	switch {
	case len(tables) > 0:
		return "roa_check " + strings.Join(tables, ", ")
	case ev.tableUnresolved:
		return "roa_check with a table birdy cannot name"
	}
	return "no roa_check"
}

func rpkiViaFunctions(object rpkiCodeObject, objects []rpkiCodeObject,
	evidence map[*birdcfg.Node]rpkiCodeEvidence) []string {
	var via []string
	reached := evidence[object.node].functions
	for _, candidate := range objects {
		if candidate.kind != rpkiPolicyKindFunction || candidate.name == object.name {
			continue
		}
		if reached[candidate.name] && len(evidence[candidate.node].tables) > 0 {
			via = append(via, candidate.name)
		}
	}
	return via
}

func rpkiObjectProblem(object rpkiCodeObject, objects []rpkiCodeObject, ev rpkiCodeEvidence) string {
	if count := rpkiObjectsNamed(objects, object.name, object.kind); count > 1 {
		return "The config declares this " + object.kind + " more than once, so birdy cannot tell the declarations apart."
	}
	if names := slices.Sorted(maps.Keys(ev.ambiguousCalls)); len(names) > 0 {
		return "A function it calls is declared more than once (" + strings.Join(names, ", ") +
			"), so birdy does not follow that call."
	}
	return ""
}

func rpkiObjectsNamed(objects []rpkiCodeObject, name, kind string) int {
	count := 0
	for _, object := range objects {
		if object.name == name && object.kind == kind {
			count++
		}
	}
	return count
}

func rpkiFunctionPeers(name string, included []rpkiCodeObject,
	evidence map[*birdcfg.Node]rpkiCodeEvidence, imports map[string][]adaptiveRPKIPeerUse) []adaptiveRPKIPeerUse {
	var peers []adaptiveRPKIPeerUse
	seen := make(map[string]bool)
	for _, object := range included {
		if object.kind != rpkiPolicyKindFilter || !evidence[object.node].functions[name] {
			continue
		}
		for _, use := range imports[object.name] {
			if seen[use.Name] {
				continue
			}
			seen[use.Name] = true
			peers = append(peers, use)
		}
	}
	return peers
}

func rpkiFunctionCallers(name string, included []rpkiCodeObject,
	evidence map[*birdcfg.Node]rpkiCodeEvidence) []string {
	var callers []string
	for _, object := range included {
		if object.name != name && evidence[object.node].functions[name] {
			callers = append(callers, object.name)
		}
	}
	return callers
}

// rpkiImportUsers maps a filter name to the peers whose effective import channel
// names it. A staged channel assignment replaces the file's value, so the card
// shows what an apply would write.
func rpkiImportUsers(parsed *birdcfg.ParsedConfig, pending configmap.Draft) map[string][]adaptiveRPKIPeerUse {
	users := make(map[string][]adaptiveRPKIPeerUse)
	staged := stagedPeerDrafts(pending)
	for _, peer := range configmap.ProjectConfig(parsed).Peers {
		draft, hasDraft := staged[peer.Name]
		if hasDraft && draft.Kind == configmap.ChangeDelete {
			continue
		}
		for _, family := range []string{"ipv4", "ipv6"} {
			imported, ok := rpkiPeerImportOf(peer, draft, family)
			if !ok {
				continue
			}
			users[imported.name] = appendRPKIPeerUse(users[imported.name],
				adaptiveRPKIPeerUse{Name: peer.Name, Staged: imported.staged})
		}
	}
	return users
}

type rpkiPeerImport struct {
	name   string
	staged bool
}

func rpkiPeerImportOf(peer configmap.BGPSession, draft configmap.PeerDraft, family string) (rpkiPeerImport, bool) {
	stated := rpkiStatedImport(peer, family)
	merged := stated
	if draft.Kind == configmap.ChangeUpdate {
		for _, channel := range draft.Channels {
			if channel.Family != family {
				continue
			}
			if channel.RemoveImport {
				merged = ""
				continue
			}
			if channel.Import != nil {
				merged = rpkiFilterName(channel.Import)
			}
		}
	}
	if merged == "" {
		return rpkiPeerImport{}, false
	}
	return rpkiPeerImport{name: merged, staged: merged != stated}, true
}

func rpkiStatedImport(peer configmap.BGPSession, family string) string {
	for _, channel := range peer.Channels {
		if channel.Family == family {
			return rpkiChannelFilterName(channel.Import)
		}
	}
	return ""
}

func rpkiChannelFilterName(filter configmap.ChannelFilter) string {
	if filter.Mode != configmap.FilterNamed {
		return ""
	}
	return filter.Name
}

func rpkiFilterName(ref *configmap.ChannelFilterRef) string {
	if ref.Mode != configmap.FilterNamed {
		return ""
	}
	return ref.Name
}

func appendRPKIPeerUse(uses []adaptiveRPKIPeerUse, use adaptiveRPKIPeerUse) []adaptiveRPKIPeerUse {
	for at := range uses {
		if uses[at].Name == use.Name {
			uses[at].Staged = uses[at].Staged || use.Staged
			return uses
		}
	}
	return append(uses, use)
}

func stagedPeerDrafts(pending configmap.Draft) map[string]configmap.PeerDraft {
	staged := make(map[string]configmap.PeerDraft, len(pending.Peers))
	for _, peer := range pending.Peers {
		staged[peer.Name] = peer
	}
	return staged
}

// rpkiEvidenceOf walks one filter or function. A call is followed only when the
// callee is a function this config declares exactly once; an ambiguous or
// undeclared name stays a word in the code.
func rpkiEvidenceOf(object rpkiCodeObject, functions map[string][]*birdcfg.Node) rpkiCodeEvidence {
	walker := rpkiCodeWalker{
		functions: functions,
		evidence: rpkiCodeEvidence{
			tables:         make(map[string]bool),
			functions:      make(map[string]bool),
			ambiguousCalls: make(map[string]bool),
		},
		visited: make(map[string]bool),
	}
	if object.kind == rpkiPolicyKindFunction {
		walker.visited[object.name] = true
	}
	walker.node(object.node)
	return walker.evidence
}

type rpkiCodeWalker struct {
	functions map[string][]*birdcfg.Node
	evidence  rpkiCodeEvidence
	visited   map[string]bool
}

func (w *rpkiCodeWalker) node(node *birdcfg.Node) {
	w.expr(node.Expr)
	for _, child := range node.Body {
		w.node(child)
	}
	for _, child := range node.Else {
		w.node(child)
	}
}

func (w *rpkiCodeWalker) expr(expr birdcfg.Expr) {
	switch e := expr.(type) {
	case *birdcfg.ExprCall:
		w.call(e)
	case *birdcfg.ExprBinary:
		w.expr(e.Left)
		w.expr(e.Right)
	case *birdcfg.ExprUnary:
		w.expr(e.Operand)
	case *birdcfg.ExprGroup:
		w.expr(e.Inner)
	case *birdcfg.ExprMember:
		w.expr(e.Object)
	case *birdcfg.ExprTuple:
		for _, item := range e.Items {
			w.expr(item)
		}
	case *birdcfg.ExprSet:
		for _, item := range e.Items {
			w.expr(item)
		}
	}
}

func (w *rpkiCodeWalker) call(call *birdcfg.ExprCall) {
	if callee, ok := call.Callee.(*birdcfg.ExprIdent); ok {
		if callee.Name == "roa_check" {
			w.roaCheck(call.Args)
		} else {
			w.follow(callee.Name)
		}
	}
	w.expr(call.Callee)
	for _, arg := range call.Args {
		w.expr(arg)
	}
}

func (w *rpkiCodeWalker) follow(name string) {
	nodes := w.functions[name]
	switch {
	case len(nodes) == 0:
		return
	case len(nodes) > 1:
		w.evidence.ambiguousCalls[name] = true
	case w.visited[name]:
		return
	default:
		w.visited[name] = true
		w.evidence.functions[name] = true
		w.node(nodes[0])
	}
}

func (w *rpkiCodeWalker) roaCheck(args []birdcfg.Expr) {
	if len(args) == 0 {
		w.evidence.tableUnresolved = true
		return
	}
	switch table := args[0].(type) {
	case *birdcfg.ExprIdent:
		w.evidence.tables[table.Name] = true
	case *birdcfg.ExprLiteral:
		w.evidence.tables[table.Text] = true
	default:
		w.evidence.tableUnresolved = true
	}
}
