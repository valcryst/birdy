package birdmigrate

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// BIRD 3 still assumes MD5 but warns, so the explicit option keeps a warning-free
// candidate without changing the session's authentication. It is only added when
// neither the block nor a template it inherits from names a method: that is a
// decision the migration does not override.
func (p *planner) planAuthentication() {
	declarations := p.bgpDeclarations()
	byName := make(map[string]*bgpDeclaration, len(declarations))
	for _, declaration := range declarations {
		if declaration.name != "" {
			byName[declaration.name] = declaration
		}
	}
	for _, declaration := range declarations {
		p.planBGPAuthentication(declaration, byName)
	}
}

type bgpDeclaration struct {
	node      *birdcfg.Node
	file      *birdcfg.File
	name      string
	from      string
	template  bool
	auth      *birdcfg.Node
	passwords []*birdcfg.Node
}

func (p *planner) bgpDeclarations() []*bgpDeclaration {
	var declarations []*bgpDeclaration
	for _, file := range p.parsed.Files {
		for _, node := range file.Nodes {
			if !isBGPDeclaration(node) {
				continue
			}
			declarations = append(declarations, newBGPDeclaration(file, node))
		}
	}
	return declarations
}

func isBGPDeclaration(node *birdcfg.Node) bool {
	if node.Kind != birdcfg.NodeProtocol && node.Kind != birdcfg.NodeTemplate {
		return false
	}
	words := headWords(node)
	return len(words) > 1 && words[1] == "bgp"
}

func newBGPDeclaration(file *birdcfg.File, node *birdcfg.Node) *bgpDeclaration {
	declaration := &bgpDeclaration{
		node:     node,
		file:     file,
		template: node.Kind == birdcfg.NodeTemplate,
	}
	words := headWords(node)
	if len(words) > 2 && words[2] != "from" {
		declaration.name = words[2]
	}
	for i, word := range words {
		if word == "from" && i+1 < len(words) {
			declaration.from = words[i+1]
			break
		}
	}
	for _, option := range node.Body {
		switch headKey(option) {
		case "authentication":
			declaration.auth = option
		case "password":
			declaration.passwords = append(declaration.passwords, option)
		}
	}
	return declaration
}

func (p *planner) planBGPAuthentication(declaration *bgpDeclaration, byName map[string]*bgpDeclaration) {
	switch {
	case len(declaration.passwords) == 0:
		return
	case len(declaration.passwords) > 1:
		p.report.addDiagnostic(declaration.node.Span,
			fmt.Sprintf("migration: %s has %d password options; authentication left unchanged",
				declaration.describe(), len(declaration.passwords)))
	case declaration.auth != nil:
		p.planExplicitAuthentication(declaration)
	default:
		p.planInheritedAuthentication(declaration, byName)
	}
}

func (p *planner) planExplicitAuthentication(declaration *bgpDeclaration) {
	method := optionValue(declaration.auth)
	if method == "md5" {
		return
	}
	p.report.addDiagnostic(declaration.auth.Span,
		fmt.Sprintf("migration: %s sets authentication %s next to password; left unchanged",
			declaration.describe(), method))
}

func (p *planner) planInheritedAuthentication(declaration *bgpDeclaration, byName map[string]*bgpDeclaration) {
	auth, found, known := inheritedAuthentication(declaration, byName)
	switch {
	case !known:
		p.report.addDiagnostic(declaration.node.Span,
			fmt.Sprintf("migration: %s inherits from %q, which is not in the parsed config; authentication left unchanged",
				declaration.describe(), declaration.from))
	case found && auth == "md5":
		return
	case found:
		p.report.addDiagnostic(declaration.passwords[0].Span,
			fmt.Sprintf("migration: %s inherits authentication %s with its password; left unchanged",
				declaration.describe(), auth))
	default:
		p.addAuthentication(declaration)
	}
}

func (p *planner) addAuthentication(declaration *bgpDeclaration) {
	password := declaration.passwords[0]
	indent := lineIndent(declaration.file.Source.Text, password.Span.Start.Offset)
	p.addEdit(insertAt(declaration.file.Source.Path, password.Span.Start.Offset),
		"authentication md5;\n"+indent)
	p.report.addChange(RuleAuthentication, password.Span,
		fmt.Sprintf("add authentication md5 to %s", declaration.describe()))
}

// known is false when the from chain names a block the config does not hold, which
// is not a basis for adding an option.
func inheritedAuthentication(declaration *bgpDeclaration, byName map[string]*bgpDeclaration) (string, bool, bool) {
	current := declaration
	seen := make(map[string]bool, len(byName))
	for current.from != "" {
		parent, ok := byName[current.from]
		if !ok || seen[parent.name] {
			return "", false, false
		}
		seen[parent.name] = true
		if parent.auth != nil {
			return optionValue(parent.auth), true, true
		}
		current = parent
	}
	return "", false, true
}

func optionValue(node *birdcfg.Node) string {
	values := make([]string, 0, len(node.Values))
	for _, token := range node.Values {
		values = append(values, token.Text)
	}
	return strings.Join(values, " ")
}

func (d *bgpDeclaration) describe() string {
	kind := "protocol bgp"
	if d.template {
		kind = "template bgp"
	}
	if d.name == "" {
		return kind
	}
	return kind + " " + d.name
}
