package configmap

import (
	"errors"
	"fmt"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

type declarationKind uint8

const (
	declareProtocol declarationKind = iota + 1
	declareTemplate
	declareFilter
	declareDefine
)

// declaration identifies one named object of a config: a protocol or template of
// one type, a filter, or a define. An unnamed block carries an empty name, which
// is the name ProjectConfig reports for it.
type declaration struct {
	kind  declarationKind
	proto string
	name  string
}

// blockRef is where a block or statement stands: the file whose text its spans
// address and its node.
type blockRef struct {
	file *birdcfg.File
	node *birdcfg.Node
}

// source returns the text the ref's spans point into.
func (r blockRef) source() string {
	return r.file.Source.Text
}

// configIndex is where the objects of one parsed config stand: the block of every
// protocol, template, filter and define, the router id statements, and how often
// each name appears as a token anywhere in the config, which is what a reference
// check reads.
type configIndex struct {
	files    []*birdcfg.File
	decls    map[declaration][]blockRef
	routerID []blockRef
	uses     map[string]int
}

// newConfigIndex indexes one parsed config. A config with diagnostics has no
// index: what the parser could not read is no baseline to write from, the same
// rule birdcfg.BuildFileSet applies.
func newConfigIndex(parsed *birdcfg.ParsedConfig) (*configIndex, error) {
	if parsed == nil || len(parsed.Files) == 0 {
		return nil, errors.New("config index error: no parsed config")
	}
	if len(parsed.Diagnostics) != 0 {
		return nil, fmt.Errorf("config index error: the config has %d diagnostics, first at %s",
			len(parsed.Diagnostics), parsed.Diagnostics[0].String())
	}
	index := &configIndex{
		files: parsed.Files,
		decls: make(map[declaration][]blockRef),
		uses:  make(map[string]int),
	}
	for _, file := range parsed.Files {
		index.collectNameUses(file)
		for _, node := range file.Nodes {
			index.collectDeclaration(file, node)
		}
	}
	return index, nil
}

// collectNameUses counts the identifier tokens of one file. A reference to a
// define, a filter or a template is an identifier wherever it stands, including
// inside filter code the AST keeps as an expression, so the token stream is the
// honest source for a reference check.
func (i *configIndex) collectNameUses(file *birdcfg.File) {
	// The same bytes parsed without a diagnostic above, so this second lex
	// reports nothing but the tokens the count needs.
	tokens, _ := birdcfg.LexConfigText(file.Source.Path, file.Source.Text)
	for _, token := range tokens {
		if token.Kind == birdcfg.TokenIdentifier {
			i.uses[token.Text]++
		}
	}
}

func (i *configIndex) collectDeclaration(file *birdcfg.File, node *birdcfg.Node) {
	ref := blockRef{file: file, node: node}
	switch node.Kind {
	case birdcfg.NodeProtocol, birdcfg.NodeTemplate:
		i.collectBlockDeclaration(ref)
	case birdcfg.NodeFilter:
		i.add(declareFilter, "", secondWord(node), ref)
	case birdcfg.NodeDefine:
		i.add(declareDefine, "", secondWord(node), ref)
	case birdcfg.NodeRouterID:
		i.routerID = append(i.routerID, ref)
	}
}

func (i *configIndex) collectBlockDeclaration(ref blockRef) {
	words := statementWords(ref.node)
	if len(words) < 2 {
		return
	}
	kind := declareProtocol
	if ref.node.Kind == birdcfg.NodeTemplate {
		kind = declareTemplate
	}
	i.add(kind, words[1], protocolName(ref.node), ref)
}

// add appends a declaration under the name it is addressed by; protocolName
// leaves the name in front of "from" empty.
func (i *configIndex) add(kind declarationKind, proto, name string, ref blockRef) {
	key := declaration{kind: kind, proto: proto, name: name}
	i.decls[key] = append(i.decls[key], ref)
}

func (i *configIndex) blocks(decl declaration) []blockRef {
	return i.decls[decl]
}

// declaresName reports whether a word appears anywhere in the config as a token,
// which is what a name a draft adds must not do.
func (i *configIndex) declaresName(name string) bool {
	return i.uses[name] > 0
}

// usedByAnother reports whether a name appears in more tokens than the one place
// that declares it, which is what a delete has to check before it removes the
// declaration the rest of the config still refers to.
func (i *configIndex) usedByAnother(name string) bool {
	return i.uses[name] > 1
}

// entry returns the entry file of the config, the file a new object goes into when
// the draft names no other.
func (i *configIndex) entry() *birdcfg.File {
	return i.files[0]
}

func secondWord(node *birdcfg.Node) string {
	words := statementWords(node)
	if len(words) < 2 {
		return ""
	}
	return words[1]
}
