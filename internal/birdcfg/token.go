package birdcfg

type TokenKind uint8

const (
	TokenIdentifier TokenKind = iota + 1
	TokenKeyword
	TokenString
	TokenNumber
	TokenIPv4
	TokenIPv6
	TokenPrefix

	// TokenPrefixRange is one token because the brace belongs to the prefix, not to a block.
	TokenPrefixRange

	TokenOperator
	TokenPunctuation

	// TokenInvalid is accompanied by a diagnostic, and the parser skips it so the rest of the file is still read.
	TokenInvalid

	TokenEOF
)

// BIRD's own reserved-word table is deliberately not mirrored: it is table data
// from a GPL source and adds nothing the parser needs, so every other option key or
// filter attribute stays an identifier and is handled generically.
func isConfigKeyword(word string) bool {
	switch word {
	case "cli", "define", "else", "filter", "function", "if", "include",
		"ipv4", "ipv6", "log", "protocol", "roa4", "roa6", "router",
		"table", "template":
		return true
	}
	return false
}

type TriviaKind uint8

const (
	TriviaWhitespace TriviaKind = iota + 1
	TriviaLineComment
	TriviaBlockComment
)

type Trivia struct {
	Kind TriviaKind
	Text string
	Span Span
}

// Leading holds every byte between the previous token and this one, so writing each
// token's leading trivia followed by its text reproduces the source exactly.
type Token struct {
	Kind    TokenKind
	Text    string
	Span    Span
	Leading []Trivia
}
