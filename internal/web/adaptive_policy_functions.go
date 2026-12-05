package web

import (
	"github.com/floreabogdan/birdy/internal/birdcfg"
	birdconf "github.com/floreabogdan/birdy/internal/render"
)

type adaptivePolicyFunction struct {
	Name string
	Code string
}

// CalledFunctions shows only declarations referenced by the body rendered with the form.
func (v adaptivePolicyFormView) CalledFunctions() []adaptivePolicyFunction {
	if len(v.functionSources) == 0 {
		return nil
	}
	tokens, diags := birdcfg.LexConfigText("filter body", v.Body)
	if len(diags) != 0 {
		return nil
	}
	seen := make(map[string]bool)
	var functions []adaptivePolicyFunction
	for at, token := range tokens[:len(tokens)-1] {
		next := tokens[at+1]
		if token.Kind != birdcfg.TokenIdentifier || next.Kind != birdcfg.TokenPunctuation || next.Text != "(" {
			continue
		}
		if at > 0 && tokens[at-1].Text == "." {
			continue
		}
		if code := v.functionSources[token.Text]; code != "" && !seen[token.Text] {
			seen[token.Text] = true
			functions = append(functions, adaptivePolicyFunction{Name: token.Text, Code: birdconf.MaskPasswords(code)})
		}
	}
	return functions
}

func adaptiveFunctionSources(parsed *birdcfg.ParsedConfig) map[string]string {
	sources := make(map[string]string)
	for _, file := range parsed.Files {
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeFunction || len(node.Head) < 2 {
				continue
			}
			name := node.Head[1].Text
			if _, ambiguous := sources[name]; ambiguous {
				sources[name] = ""
				continue
			}
			sources[name] = file.Source.Text[node.Span.Start.Offset:node.Span.End.Offset]
		}
	}
	return sources
}
