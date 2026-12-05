package configmap

import (
	"strconv"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func (u *draftBuilder) applyRPKIServers(servers []RPKIServerDraft) {
	for _, draft := range servers {
		object := rpkiObject(draft.Name)
		if !u.claim("rpki:"+draft.Name, object, "") {
			continue
		}
		ref, ok := u.protocolRef("rpki", draft.Name, object)
		if !ok {
			continue
		}
		switch draft.Kind {
		case ChangeUpdate:
			if !u.nameRPKIServer(draft, ref, object) {
				continue
			}
			u.updateRPKIServer(draft, ref, object)
		case ChangeDelete:
			u.edits = append(u.edits, deleteStatement(ref))
		default:
			u.block(object, "", reasonCreateBlockMissing, birdcfg.Span{})
		}
	}
}

func (u *draftBuilder) applyBMPStations(stations []BMPStationDraft) {
	for _, draft := range stations {
		object := bmpObject(draft.Name)
		if !u.claim("bmp:"+draft.Name, object, "") {
			continue
		}
		if draft.Kind == ChangeCreate {
			u.createBMPStation(draft, object)
			continue
		}
		ref, ok := u.protocolRef("bmp", draft.Name, object)
		if !ok {
			continue
		}
		switch draft.Kind {
		case ChangeUpdate:
			u.updateBMPStation(draft, ref, object)
		case ChangeDelete:
			u.edits = append(u.edits, deleteStatement(ref))
		default:
			u.block(object, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

// createBMPStation renders the protocol bmp block a draft adds. The block goes to the
// end of the entry file, behind every include, so the name it takes is declared last.
func (u *draftBuilder) createBMPStation(draft BMPStationDraft, object string) {
	if !u.newNameWritable(object, draft.Name) {
		return
	}
	statements, ok := u.newBMPStatements(draft, object)
	if !ok {
		return
	}
	u.appendBlock(u.index.entry(), renderConfigBlock("protocol bmp "+draft.Name, statements))
}

// newBMPStatements renders the statements of a new protocol bmp block in the order
// the BIRD example and the native page write them: the station, its RIB views, then
// the send buffer.
func (u *draftBuilder) newBMPStatements(draft BMPStationDraft, object string) ([]string, bool) {
	station, ok := u.newBMPStationStatement(draft, object)
	if !ok {
		return nil, false
	}
	statements := []string{station}
	if draft.PrePolicy != nil && *draft.PrePolicy {
		statements = append(statements, "monitoring rib in pre_policy;")
	}
	if draft.PostPolicy != nil && *draft.PostPolicy {
		statements = append(statements, "monitoring rib in post_policy;")
	}
	if draft.TxBufferLimit == nil {
		return statements, true
	}
	if problem := bmpBufferLimitProblem(*draft.TxBufferLimit); problem != "" {
		u.block(object, "tx buffer limit", problem, birdcfg.Span{})
		return nil, false
	}
	return append(statements, "tx buffer limit "+strconv.FormatInt(*draft.TxBufferLimit, 10)+";"), true
}

// newBMPStationStatement renders the one statement BIRD needs to reach the collector.
// Both parts are required: a protocol bmp without an address or a port does not load.
func (u *draftBuilder) newBMPStationStatement(draft BMPStationDraft, object string) (string, bool) {
	if draft.Address == nil || draft.Port == nil {
		u.block(object, "station", reasonCreateNeedsStation, birdcfg.Span{})
		return "", false
	}
	if problem := validateDraftValue(valueAddress, *draft.Address); problem != "" {
		u.block(object, "station", problem, birdcfg.Span{})
		return "", false
	}
	if *draft.Port < 1 || *draft.Port > 65535 {
		u.block(object, "station", reasonStationPort, birdcfg.Span{})
		return "", false
	}
	return "station address ip " + *draft.Address + " port " + strconv.FormatInt(*draft.Port, 10) + ";", true
}

// bmpBufferLimitProblem reports why BIRD would refuse a send buffer limit, or an
// empty string when it takes the value.
func bmpBufferLimitProblem(limit int64) string {
	if limit < 1 {
		return reasonBufferLimitRange
	}
	return ""
}

func rpkiObject(name string) string {
	if name == "" {
		return "rpki"
	}
	return "rpki " + name
}

func bmpObject(name string) string {
	if name == "" {
		return "bmp"
	}
	return "bmp " + name
}

// protocolRef returns the protocol block a draft names. An empty name addresses the
// only block of that type, which is how the corpus declares its rpki and bmp
// protocols; a config with several unnamed blocks cannot be addressed that way.
func (u *draftBuilder) protocolRef(proto, name, object string) (blockRef, bool) {
	if name != "" {
		return u.resolve(declaration{kind: declareProtocol, proto: proto, name: name}, object, "", reasonProtocolMissing)
	}
	refs := u.index.blocks(declaration{kind: declareProtocol, proto: proto})
	switch len(refs) {
	case 1:
		return refs[0], true
	case 0:
		u.block(object, "", reasonProtocolMissing, birdcfg.Span{})
	default:
		u.block(object, "", reasonProtocolAmbiguous, refs[0].node.Span)
	}
	return blockRef{}, false
}

func (u *draftBuilder) updateRPKIServer(draft RPKIServerDraft, ref blockRef, object string) {
	u.updateRemote(ref, object, draft.Host, draft.Port)
	u.updateRPKITimer(ref, object, "retry", draft.Retry)
	u.updateRPKITimer(ref, object, "refresh", draft.Refresh)
	u.updateRPKITimer(ref, object, "expire", draft.Expire)
}

// updateRemote rewrites the address and the port of an RTR endpoint. The projection
// reads the statement first, so its report refuses a statement that carries options
// birdy does not write.
func (u *draftBuilder) updateRemote(ref blockRef, object string, host *string, port *int64) {
	if host == nil && port == nil {
		return
	}
	nodes := childStatements(ref, "remote")
	if len(nodes) != 1 {
		u.blockChildCount(nodes, object, "remote")
		return
	}
	server := RPKIServer{}
	projectRPKIRemote(ref.source(), nodes[0], &server)
	if len(server.Unsupported) != 0 || server.Host.Origin == 0 {
		u.block(object, "remote", reasonRemoteShape, nodes[0].Span)
		return
	}
	if problem := u.replaceValue(ref, draftTarget{object, "remote"}, host, valueAddress, server.Host.Span); problem != "" {
		return
	}
	if port == nil {
		return
	}
	if server.Port.Origin == 0 {
		u.block(object, "remote", reasonRemoteShape, nodes[0].Span)
		return
	}
	u.replaceValue(ref, draftTarget{object, "remote"}, numberText(port), valueNumber, server.Port.Span)
}

func (u *draftBuilder) updateRPKITimer(ref blockRef, object, keyword string, value *int64) {
	if value == nil {
		return
	}
	nodes := childStatements(ref, keyword)
	if len(nodes) != 1 {
		u.blockChildCount(nodes, object, keyword)
		return
	}
	var target ModelValue
	var problems []UnsupportedConstruct
	projectRPKITimer(ref.source(), nodes[0], &target, &problems)
	if len(problems) != 0 || target.Origin == 0 {
		u.block(object, keyword, reasonTimerShape, nodes[0].Span)
		return
	}
	u.replaceValue(ref, draftTarget{object, keyword}, numberText(value), valueNumber, target.Span)
}

// replaceValue rewrites one value in place, so the words around it keep their
// spelling, and records why the draft value cannot stand there. A nil value leaves
// the bytes alone.
func (u *draftBuilder) replaceValue(ref blockRef, target draftTarget, value *string, kind valueKind, span birdcfg.Span) string {
	if value == nil {
		return ""
	}
	if problem := validateDraftValue(kind, *value); problem != "" {
		u.block(target.object, target.field, problem, birdcfg.Span{})
		return problem
	}
	u.replaceSpan(ref, span, renderedValue(kind, *value), target.object, target.field)
	return ""
}

func (u *draftBuilder) updateBMPStation(draft BMPStationDraft, ref blockRef, object string) {
	if draft.PrePolicy != nil || draft.PostPolicy != nil {
		u.block(object, "monitoring rib in", reasonUpdateCreateField, ref.node.Span)
		return
	}
	u.updateStation(ref, object, draft.Address, draft.Port)
	u.updateTxBufferLimit(ref, object, draft.TxBufferLimit)
}

// updateStation rewrites the collector of a bmp block. The address format ("address
// ip" or "address") is not birdy's to choose, so the projection decides what the
// statement carries and only those bytes change.
func (u *draftBuilder) updateStation(ref blockRef, object string, address *string, port *int64) {
	if address == nil && port == nil {
		return
	}
	nodes := childStatements(ref, "station")
	if len(nodes) != 1 {
		u.blockChildCount(nodes, object, "station")
		return
	}
	station := BMPStation{}
	projectBMPAddress(ref.source(), nodes[0], &station)
	if len(station.Unsupported) != 0 || station.Address.Origin == 0 {
		u.block(object, "station", reasonStationShape, nodes[0].Span)
		return
	}
	if u.replaceValue(ref, draftTarget{object, "station"}, address, valueAddress, station.Address.Span) != "" {
		return
	}
	if port == nil {
		return
	}
	if station.Port.Origin == 0 {
		u.block(object, "station", reasonStationShape, nodes[0].Span)
		return
	}
	u.replaceValue(ref, draftTarget{object, "station"}, numberText(port), valueNumber, station.Port.Span)
}

func (u *draftBuilder) updateTxBufferLimit(ref blockRef, object string, limit *int64) {
	if limit == nil {
		return
	}
	if problem := bmpBufferLimitProblem(*limit); problem != "" {
		u.block(object, "tx buffer limit", problem, birdcfg.Span{})
		return
	}
	nodes := childStatements(ref, "tx")
	if len(nodes) > 1 {
		u.block(object, "tx buffer limit", reasonDuplicateOption, nodes[1].Span)
		return
	}
	if len(nodes) == 0 {
		text := numberText(limit)
		if problem := validateDraftValue(valueNumber, *text); problem != "" {
			u.block(object, "tx buffer limit", problem, birdcfg.Span{})
			return
		}
		u.insertStatement(ref, "tx buffer limit "+*text+";", object, "tx buffer limit")
		return
	}
	station := BMPStation{}
	projectBMPTxBuffer(ref.source(), nodes[0], &station)
	if len(station.Unsupported) != 0 || station.TxBufferLimit.Origin == 0 {
		u.block(object, "tx buffer limit", reasonBufferShape, nodes[0].Span)
		return
	}
	u.replaceValue(ref, draftTarget{object, "tx buffer limit"}, numberText(limit), valueNumber, station.TxBufferLimit.Span)
}

func childStatements(ref blockRef, key string) []*birdcfg.Node {
	var nodes []*birdcfg.Node
	for _, child := range ref.node.Body {
		if headKey(child) == key {
			nodes = append(nodes, child)
		}
	}
	return nodes
}

func (u *draftBuilder) blockChildCount(nodes []*birdcfg.Node, object, field string) {
	if len(nodes) == 0 {
		u.block(object, field, reasonObjectMissing, birdcfg.Span{})
		return
	}
	u.block(object, field, reasonDuplicateOption, nodes[1].Span)
}
