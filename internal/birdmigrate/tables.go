package birdmigrate

import (
	"fmt"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// BIRD 3 defines the master tables implicitly, but the declarations stay in place: a
// declaration with options is still a deliberate redefinition, and removing even the
// plain form is not proven safe. A pipe's table option is not a declaration.
func (p *planner) planMasterTables() {
	for _, file := range p.parsed.Files {
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeTable {
				continue
			}
			name, ok := globalMasterTable(node)
			if !ok {
				continue
			}
			p.report.addDiagnostic(node.Span,
				fmt.Sprintf("migration: global table %s is implicit in BIRD 3; declaration left unchanged", name))
		}
	}
}

func globalMasterTable(node *birdcfg.Node) (string, bool) {
	words := headWords(node)
	if len(words) == 2 && words[0] == "table" && isMasterTableName(words[1]) {
		return words[1], true
	}
	if len(words) == 3 && (words[0] == "ipv4" || words[0] == "ipv6") &&
		words[1] == "table" && isMasterTableName(words[2]) {
		return words[2], true
	}
	return "", false
}

func isMasterTableName(name string) bool {
	return name == "master4" || name == "master6"
}
