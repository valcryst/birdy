package configmap

import (
	"cmp"
	"slices"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

// ApplyDraft turns a draft into the edits that write it into one parsed config.
//
// It reads no file and writes nothing: the edits name byte ranges of the parsed
// files, so a caller hands them to birdcfg.BuildFileSet and checks the candidate
// that produces before anything reaches a disk. The draft is applied as a whole,
// so a caller never writes the part that happened to be unambiguous: when one
// change cannot be written exactly, no edit comes back and the UpdateError names
// every refusal.
func ApplyDraft(parsed *birdcfg.ParsedConfig, draft Draft) ([]birdcfg.Edit, error) {
	index, err := newConfigIndex(parsed)
	if err != nil {
		return nil, err
	}
	builder := &draftBuilder{
		index:      index,
		projection: ProjectConfig(parsed),
		claimed:    make(map[string]bool),
		appends:    make(map[*birdcfg.File][]string),
		inserts:    make(map[insertAnchor]*insertPlan),
	}
	builder.applyRouterID(draft.RouterID)
	builder.applyBGPTemplates(draft.BGPTemplates)
	builder.applyPeers(draft.Peers)
	builder.applyPolicies(draft.Policies)
	builder.applySets(draft.PrefixSets, setPrefixes)
	builder.applySets(draft.ASSets, setASNs)
	builder.applyCommunities(draft.Communities)
	builder.applyStaticRoutes(draft.StaticRoutes)
	builder.applyRPKIServers(draft.RPKIServers)
	builder.applyBMPStations(draft.BMPStations)
	if len(builder.blocked) != 0 {
		return nil, &UpdateError{Blocked: builder.blocked}
	}
	return builder.finish(), nil
}

// draftBuilder collects the edits and the refusals of one draft, so no rubric has
// to know how another one writes.
type draftBuilder struct {
	index *configIndex

	// projection is read for the effective view of a peer, template included,
	// so a write never rests on the peer's own statements alone.
	projection *Projection

	claimed map[string]bool
	edits   []birdcfg.Edit
	blocked []DraftBlocker

	appends map[*birdcfg.File][]string
	inserts map[insertAnchor]*insertPlan
}

func (u *draftBuilder) block(object, field, reason string, span birdcfg.Span) {
	u.blocked = append(u.blocked, DraftBlocker{
		Object: object,
		Field:  field,
		Reason: reason,
		Span:   span,
	})
}

// claim reports whether this is the first change of the draft for one object. Two
// changes for one object are refused: the second would be written against bytes
// the first already rewrote.
func (u *draftBuilder) claim(key, object, field string) bool {
	if u.claimed[key] {
		u.block(object, field, reasonDuplicateDraft, birdcfg.Span{})
		return false
	}
	u.claimed[key] = true
	return true
}

// newNameWritable checks a name a draft writes, for a block it adds and for a
// rename: one word the config does not use for any object, since BIRD keeps
// protocols, templates, filters and defines in one namespace.
func (u *draftBuilder) newNameWritable(object, name string) bool {
	if problem := validateDraftValue(valueWord, name); problem != "" {
		u.block(object, "name", problem, birdcfg.Span{})
		return false
	}
	if u.index.declaresName(name) {
		u.block(object, "", reasonNameTaken, birdcfg.Span{})
		return false
	}
	return true
}

// resolve returns the one block a declaration names and records why it cannot be
// written when there is none or more than one.
func (u *draftBuilder) resolve(decl declaration, object, field, missing string) (blockRef, bool) {
	refs := u.index.blocks(decl)
	switch len(refs) {
	case 1:
		return refs[0], true
	case 0:
		u.block(object, field, missing, birdcfg.Span{})
	default:
		u.block(object, field, reasonNameDuplicate, refs[0].node.Span)
	}
	return blockRef{}, false
}

func (u *draftBuilder) appendBlock(file *birdcfg.File, block string) {
	u.appends[file] = append(u.appends[file], block)
}

func (u *draftBuilder) insert(anchor insertAnchor, statement string) {
	u.planAt(anchor).addStatement(statement)
}

// insertDefinition schedules a statement that declares a name, which every filter at
// the same anchor has to follow.
func (u *draftBuilder) insertDefinition(anchor insertAnchor, statement string) {
	u.planAt(anchor).addDefinition(statement)
}

// planAt returns the plan of one anchor, creating it on first use.
func (u *draftBuilder) planAt(anchor insertAnchor) *insertPlan {
	plan, ok := u.inserts[anchor]
	if !ok {
		plan = &insertPlan{}
		u.inserts[anchor] = plan
	}
	return plan
}

// insertStatement schedules a new statement inside a block, next to the block's
// own statements, and reports a block whose braces leave no room for one.
func (u *draftBuilder) insertStatement(ref blockRef, statement, object, field string) bool {
	anchor, ok := bodyInsertAnchor(ref)
	if !ok {
		u.block(object, field, reasonBlockNoBody, ref.node.Span)
		return false
	}
	u.insert(anchor, statement)
	return true
}

// finish returns every edit of the draft in one deterministic order, so a caller
// sees the same slice for the same config and draft.
func (u *draftBuilder) finish() []birdcfg.Edit {
	edits := slices.Clone(u.edits)
	for anchor, plan := range u.inserts {
		edits = append(edits, anchor.edit(plan.ordered()))
	}
	for file, blocks := range u.appends {
		edits = append(edits, appendAtEnd(file, blocks))
	}
	slices.SortStableFunc(edits, func(a, b birdcfg.Edit) int {
		if byFile := cmp.Compare(a.Span.File, b.Span.File); byFile != 0 {
			return byFile
		}
		if byOffset := cmp.Compare(a.Span.Start.Offset, b.Span.Start.Offset); byOffset != 0 {
			return byOffset
		}
		return cmp.Compare(a.Text, b.Text)
	})
	return edits
}

func (u *draftBuilder) applyRouterID(value *string) {
	if value == nil {
		return
	}
	if problem := validateDraftValue(valueAddress, *value); problem != "" {
		u.block("", "router id", problem, birdcfg.Span{})
		return
	}
	statement := "router id " + *value + ";"
	switch refs := u.index.routerID; len(refs) {
	case 1:
		u.replaceSpan(refs[0], refs[0].node.Span, statement, "", "router id")
	case 0:
		u.insert(beforeFirstStatement(u.index.entry()), statement)
	default:
		u.block("", "router id", reasonNameDuplicate, refs[0].node.Span)
	}
}

// replaceSpan rewrites one byte range of a file and records why a comment in it
// would be lost, so a replacement never silently drops what stands between the
// tokens it covers.
func (u *draftBuilder) replaceSpan(ref blockRef, span birdcfg.Span, text, object, field string) bool {
	if carriesComment(ref.source(), span) {
		u.block(object, field, reasonCommentInSpan, span)
		return false
	}
	u.edits = append(u.edits, birdcfg.Edit{Span: span, Text: text})
	return true
}

// projectedSession returns the projection of the peer or template block a node
// is, matched by the node's span.
func (u *draftBuilder) projectedSession(node *birdcfg.Node) (BGPSession, bool) {
	for _, sessions := range [][]BGPSession{u.projection.Peers, u.projection.PeerTemplates} {
		for _, session := range sessions {
			if session.Span == node.Span {
				return session, true
			}
		}
	}
	return BGPSession{}, false
}

// filterBinding is one named filter a draft references from a channel direction:
// where the reference stands, the channel it goes into, and the reading position it
// has to precede.
type filterBinding struct {
	object    string
	field     string
	name      string
	family    string
	direction string
	limit     int
}

// resolveFilter reports whether the config declares the one filter a channel
// may reference from the reading position limit, and records why the reference
// cannot be written otherwise. BIRD resolves a filter name where the statement
// stands, so the filter has to come first in the order BIRD reads the files. A
// filter that states a channel direction of its own fits only that one.
func (u *draftBuilder) resolveFilter(b filterBinding) bool {
	refs := u.index.blocks(declaration{kind: declareFilter, name: b.name})
	switch len(refs) {
	case 1:
		if !u.index.readsBefore(refs[0].node, b.limit) {
			u.block(b.object, b.field, reasonFilterForward, refs[0].node.Span)
			return false
		}
		if reason := filterChannelRefusal(filterChannelMarker(refs[0]), b.family, b.direction); reason != "" {
			u.block(b.object, b.field, reason, refs[0].node.Span)
			return false
		}
		return true
	case 0:
		u.block(b.object, b.field, reasonFilterMissing, birdcfg.Span{})
	default:
		u.block(b.object, b.field, reasonNameDuplicate, refs[0].node.Span)
	}
	return false
}
