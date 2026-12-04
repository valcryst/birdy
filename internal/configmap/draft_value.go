package configmap

import (
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// valueKind is the shape a draft value is written in, which decides how it is
// checked and how a string value is quoted.
type valueKind uint8

const (
	valueAddress valueKind = iota + 1
	valueNumber
	valueWord
	valueQuoted
	valuePrefix
	valueCommunity
)

// validateDraftValue reports why a draft value cannot stand in the config as this
// kind, or an empty string when it can. The rules are the shapes the parser
// classifies, so a value that passes reads back the way the draft meant it.
func validateDraftValue(kind valueKind, value string) string {
	if kind == valueQuoted {
		return validateQuotedValue(value)
	}
	tokens := lexDraftValue(value)
	switch kind {
	case valueAddress:
		return singleTokenProblem(tokens, reasonValueAddress, birdcfg.TokenIPv4, birdcfg.TokenIPv6)
	case valueNumber:
		return singleTokenProblem(tokens, reasonValueNumber, birdcfg.TokenNumber)
	case valuePrefix:
		return singleTokenProblem(tokens, reasonValuePrefix, birdcfg.TokenPrefix)
	case valueCommunity:
		if isCommunityTuple(tokens) {
			return ""
		}
		return reasonValueCommunity
	default:
		// A single word is the strictest shape, so a kind this function does not
		// know can never widen what is written.
		return singleTokenProblem(tokens, reasonValueWord, birdcfg.TokenIdentifier, birdcfg.TokenKeyword)
	}
}

func singleTokenProblem(tokens []birdcfg.Token, reason string, kinds ...birdcfg.TokenKind) string {
	if len(tokens) != 1 || !slices.Contains(kinds, tokens[0].Kind) {
		return reason
	}
	return ""
}

// renderedValue is a validated draft value as the config spells it: a string
// literal in quotes, everything else as written.
func renderedValue(kind valueKind, value string) string {
	if kind == valueQuoted {
		return `"` + value + `"`
	}
	return value
}

// validateQuotedValue refuses what a BIRD string cannot hold. The lexer reads a
// string without escapes, so a quote or a line break inside one would end it.
func validateQuotedValue(value string) string {
	if value == "" || strings.ContainsAny(value, "\"\r\n") {
		return reasonValueQuoted
	}
	return ""
}

// lexDraftValue splits one draft value into its tokens. What the lexer cannot
// classify stays a TokenInvalid and fails the shape check of every kind, so the
// lexical diagnostics are of no use here.
func lexDraftValue(value string) []birdcfg.Token {
	tokens, _ := birdcfg.LexConfigText("draft value", value)
	if len(tokens) != 0 && tokens[len(tokens)-1].Kind == birdcfg.TokenEOF {
		return tokens[:len(tokens)-1]
	}
	return tokens
}
