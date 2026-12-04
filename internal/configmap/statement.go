package configmap

import (
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// statementTokens returns a statement's tokens in source order. The parser
// keeps a declaration's tokens in Head and splits a known option into key words
// (Head) and arguments (Values); concatenating the two is the one list this
// package reads, so the projection survives that split.
func statementTokens(node *birdcfg.Node) []birdcfg.Token {
	if len(node.Values) == 0 {
		return node.Head
	}
	return slices.Concat(node.Head, node.Values)
}

func statementWords(node *birdcfg.Node) []string {
	return tokenTexts(statementTokens(node))
}

func tokenTexts(tokens []birdcfg.Token) []string {
	words := make([]string, 0, len(tokens))
	for _, token := range tokens {
		words = append(words, token.Text)
	}
	return words
}

func headKey(node *birdcfg.Node) string {
	if len(node.Head) == 0 {
		return ""
	}
	return node.Head[0].Text
}

// isBlock reports whether the statement owns a {...} block. NodeKind names a
// declaration rather than its shape (a protocol is NodeProtocol whether it has
// braces or not), so the source is the honest answer. An empty block followed by
// a comment before its terminator reads as no block on purpose: the updater then
// refuses the rewrite because of the comment instead of editing around it.
func isBlock(src string, node *birdcfg.Node) bool {
	if len(node.Body) > 0 {
		return true
	}
	start, end := node.Span.Start.Offset, node.Span.End.Offset
	if start < 0 || end <= start || end > len(src) {
		return false
	}
	text := strings.TrimSpace(src[start:end])
	text = strings.TrimSuffix(text, ";")
	return strings.HasSuffix(strings.TrimSpace(text), "}")
}

// statementText returns the statement exactly as written, block and leading
// trivia excluded, for a report an operator can match to the file.
func statementText(src string, node *birdcfg.Node) string {
	return sourceText(src, statementTokens(node))
}

func sourceText(src string, tokens []birdcfg.Token) string {
	if len(tokens) == 0 {
		return ""
	}
	return src[tokens[0].Span.Start.Offset:tokens[len(tokens)-1].Span.End.Offset]
}

func tokenSpan(tokens []birdcfg.Token) birdcfg.Span {
	if len(tokens) == 0 {
		return birdcfg.Span{}
	}
	return birdcfg.Span{
		File:  tokens[0].Span.File,
		Start: tokens[0].Span.Start,
		End:   tokens[len(tokens)-1].Span.End,
	}
}

// argumentValue is the statement's text from token from onward, byte for byte
// from the source. A switch without arguments yields an empty value and the
// statement's span.
func argumentValue(src string, tokens []birdcfg.Token, from int) ModelValue {
	if from >= len(tokens) {
		return ModelValue{Origin: OriginLocal, Span: tokenSpan(tokens)}
	}
	return ModelValue{
		Value:  sourceText(src, tokens[from:]),
		Origin: OriginLocal,
		Span:   tokenSpan(tokens[from:]),
	}
}

// wordsStartWith reports whether a statement's words begin with the words of an
// option key, which is how one option of several words is matched.
func wordsStartWith(words, key []string) bool {
	if len(words) < len(key) {
		return false
	}
	for at, word := range key {
		if words[at] != word {
			return false
		}
	}
	return true
}

// statementHasShape reports whether a statement carries exactly the key words plus
// count values, the shape birdy writes back. A statement that carries more is
// refused by the updater instead of being shortened.
func statementHasShape(node *birdcfg.Node, count int) bool {
	return len(statementTokens(node)) == count
}

// takeValue writes value unless an earlier statement already set the field.
// A duplicate is reported instead of silently replacing the earlier value the
// AST still carries.
func takeValue(dst *ModelValue, value ModelValue, duplicates *[]UnsupportedConstruct, entry UnsupportedConstruct) {
	if dst.Origin != 0 {
		*duplicates = append(*duplicates, entry)
		return
	}
	*dst = value
}
