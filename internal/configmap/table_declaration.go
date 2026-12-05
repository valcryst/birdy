package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// TableDeclaration is one top-level table declaration: the network type and the
// name it declares. BIRD keeps every table in one symbol namespace, so two
// declarations of the same name are a config BIRD refuses.
type TableDeclaration struct {
	Family string
	Name   string
	Span   birdcfg.Span
}

// TableDeclarations lists the top-level table declarations of a config in the
// order the config reads them, every network type included. A draft that writes a
// channel binds one of these declarations; it never adds a table of its own.
func TableDeclarations(parsed *birdcfg.ParsedConfig) []TableDeclaration {
	if parsed == nil || parsed.Root == nil {
		return nil
	}
	return collectTableDeclarations(nil, parsed.Root)
}

func collectTableDeclarations(tables []TableDeclaration, file *birdcfg.File) []TableDeclaration {
	for _, node := range file.Nodes {
		switch node.Kind {
		case birdcfg.NodeInclude:
			for _, child := range node.Include {
				tables = collectTableDeclarations(tables, child)
			}
		case birdcfg.NodeTable:
			if family, name := tableDeclaration(node); name != "" {
				tables = append(tables, TableDeclaration{Family: family, Name: name, Span: node.Span})
			}
		}
	}
	return tables
}

func tableDeclaration(node *birdcfg.Node) (family, name string) {
	words := statementWords(node)
	if len(words) != 3 || words[1] != "table" {
		return "", ""
	}
	return words[0], words[2]
}
