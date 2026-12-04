package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// projectDefine classifies a define by the shape of its value. The model has
// three objects a define can carry, a prefix set, an AS set and a single
// community; every other value stays a plain BIRD define and is reported.
func (p *Projection) projectDefine(src string, node *birdcfg.Node) {
	name, value, ok := defineValue(node)
	if !ok {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonSetDefine))
		return
	}
	if entries, isList := bracketedEntries(value); isList {
		p.projectDefineList(src, node, name, entries)
		return
	}
	if isCommunityTuple(value) {
		p.Communities = append(p.Communities, Community{
			Name:  name,
			Span:  node.Span,
			Value: ModelValue{Value: sourceText(src, value), Origin: OriginLocal, Span: tokenSpan(value)},
		})
		return
	}
	p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonSetDefine))
}

func defineValue(node *birdcfg.Node) (name string, value []birdcfg.Token, ok bool) {
	tokens := statementTokens(node)
	if len(tokens) < 4 || tokens[2].Text != "=" {
		return "", nil, false
	}
	return tokens[1].Text, tokens[3:], true
}

func (p *Projection) projectDefineList(src string, node *birdcfg.Node, name string, entries [][]birdcfg.Token) {
	switch {
	case len(entries) == 0:
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonEmptySet))
	case allPrefixEntries(entries):
		p.PrefixSets = append(p.PrefixSets, PrefixSet{Name: name, Span: node.Span, Entries: setEntries(src, entries)})
	case allASNEntries(entries):
		p.ASSets = append(p.ASSets, ASSet{Name: name, Span: node.Span, Entries: setEntries(src, entries)})
	case allCommunityEntries(entries):
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonCommunityList))
	default:
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonSetDefine))
	}
}

// bracketedEntries splits the inside of "[ ... ]" at its top-level commas. A
// comma inside a community tuple belongs to the entry, not to the list.
func bracketedEntries(tokens []birdcfg.Token) ([][]birdcfg.Token, bool) {
	if len(tokens) < 2 || tokens[0].Text != "[" || tokens[len(tokens)-1].Text != "]" {
		return nil, false
	}
	inner := tokens[1 : len(tokens)-1]
	if len(inner) == 0 {
		return nil, true
	}
	var entries [][]birdcfg.Token
	start, depth := 0, 0
	for at, token := range inner {
		switch token.Text {
		case "(":
			depth++
		case ")":
			depth--
		case ",":
			if depth != 0 {
				continue
			}
			if at == start {
				return nil, false
			}
			entries = append(entries, inner[start:at])
			start = at + 1
		}
	}
	if depth != 0 || start == len(inner) {
		return nil, false
	}
	return append(entries, inner[start:]), true
}

func allPrefixEntries(entries [][]birdcfg.Token) bool {
	for _, entry := range entries {
		if !isPrefixEntry(entry) {
			return false
		}
	}
	return true
}

func isPrefixEntry(tokens []birdcfg.Token) bool {
	switch len(tokens) {
	case 1:
		return isPrefixToken(tokens[0])
	case 2:
		return isPrefixToken(tokens[0]) && (tokens[1].Text == "+" || tokens[1].Text == "-")
	}
	return false
}

func isPrefixToken(token birdcfg.Token) bool {
	return token.Kind == birdcfg.TokenPrefix || token.Kind == birdcfg.TokenPrefixRange
}

func allASNEntries(entries [][]birdcfg.Token) bool {
	for _, entry := range entries {
		if !isASNEntry(entry) {
			return false
		}
	}
	return true
}

func isASNEntry(tokens []birdcfg.Token) bool {
	switch len(tokens) {
	case 1:
		return tokens[0].Kind == birdcfg.TokenNumber
	case 3:
		return tokens[0].Kind == birdcfg.TokenNumber && tokens[1].Text == ".." && tokens[2].Kind == birdcfg.TokenNumber
	}
	return false
}

func allCommunityEntries(entries [][]birdcfg.Token) bool {
	for _, entry := range entries {
		if !isCommunityTuple(entry) {
			return false
		}
	}
	return true
}

// isCommunityTuple recognizes "(a, b)" and "(a, b, c)" with numeric fields.
func isCommunityTuple(tokens []birdcfg.Token) bool {
	if len(tokens) != 5 && len(tokens) != 7 {
		return false
	}
	if tokens[0].Text != "(" || tokens[len(tokens)-1].Text != ")" {
		return false
	}
	if !isNumberSeparatorPair(tokens, 1) {
		return false
	}
	if len(tokens) == 5 {
		return true
	}
	return tokens[4].Text == "," && tokens[5].Kind == birdcfg.TokenNumber
}

func isNumberSeparatorPair(tokens []birdcfg.Token, at int) bool {
	return tokens[at].Kind == birdcfg.TokenNumber && tokens[at+1].Text == "," && tokens[at+2].Kind == birdcfg.TokenNumber
}

func setEntries(src string, entries [][]birdcfg.Token) []SetEntry {
	out := make([]SetEntry, 0, len(entries))
	for _, tokens := range entries {
		out = append(out, SetEntry{Value: sourceText(src, tokens), Span: tokenSpan(tokens)})
	}
	return out
}
