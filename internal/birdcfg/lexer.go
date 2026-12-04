package birdcfg

import (
	"fmt"
	"net/netip"
	"strings"
)

// LexConfigText splits one file into tokens. Every byte is either trivia leading a
// token or part of a token's text, so writing them back reproduces src. Lexing
// never stops early: an unreadable byte becomes a TokenInvalid next to a
// diagnostic, which keeps the rest of the file readable for the report.
func LexConfigText(path, src string) ([]Token, []Diagnostic) {
	l := &configTextLexer{path: path, src: src, line: 1, column: 1}
	var tokens []Token
	var diags []Diagnostic
	for {
		tok, tokDiags := l.scanToken()
		tokens = append(tokens, tok)
		diags = append(diags, tokDiags...)
		if tok.Kind == TokenEOF {
			return tokens, diags
		}
	}
}

type configTextLexer struct {
	path   string
	src    string
	pos    int
	line   int
	column int
}

func (l *configTextLexer) scanToken() (Token, []Diagnostic) {
	leading, diags := l.scanTrivia()
	start := l.position()
	if l.atEnd() {
		return Token{Kind: TokenEOF, Span: l.spanFrom(start), Leading: leading}, diags
	}
	tok, tokDiags := l.scanSignificant(start)
	tok.Leading = leading
	return tok, append(diags, tokDiags...)
}

func (l *configTextLexer) scanSignificant(start Position) (Token, []Diagnostic) {
	switch b := l.peek(); {
	case b == '"':
		return l.scanString(start)
	case isDigit(b) || isHexLetter(b) || b == ':':
		return l.scanValue(start)
	case isWordByte(b):
		return l.scanWord(start), nil
	default:
		return l.scanSymbol(start)
	}
}

func (l *configTextLexer) scanTrivia() ([]Trivia, []Diagnostic) {
	var trivia []Trivia
	var diags []Diagnostic
	for !l.atEnd() {
		switch b := l.peek(); {
		case isSpaceByte(b):
			trivia = append(trivia, l.scanWhitespace())
		case b == '#':
			trivia = append(trivia, l.scanLineComment())
		case b == '/' && l.hasPrefix("/*"):
			comment, commentDiags := l.scanBlockComment()
			trivia = append(trivia, comment)
			diags = append(diags, commentDiags...)
		default:
			return trivia, diags
		}
	}
	return trivia, diags
}

func (l *configTextLexer) scanWhitespace() Trivia {
	start := l.position()
	for !l.atEnd() && isSpaceByte(l.peek()) {
		l.advance()
	}
	return Trivia{Kind: TriviaWhitespace, Text: l.textFrom(start), Span: l.spanFrom(start)}
}

func (l *configTextLexer) scanLineComment() Trivia {
	start := l.position()
	for !l.atEnd() && l.peek() != '\n' {
		l.advance()
	}
	return Trivia{Kind: TriviaLineComment, Text: l.textFrom(start), Span: l.spanFrom(start)}
}

// BIRD does not nest block comments, so a second /* inside is reported and an
// unterminated comment ends at end of file instead of swallowing the rest of the
// config in silence.
func (l *configTextLexer) scanBlockComment() (Trivia, []Diagnostic) {
	start := l.position()
	l.advance()
	l.advance()
	var diags []Diagnostic
	nestingReported := false
	for {
		if l.atEnd() {
			diags = append(diags, Diagnostic{Span: l.spanFrom(start), Message: "lex error: unterminated block comment"})
			break
		}
		if l.hasPrefix("*/") {
			l.advance()
			l.advance()
			break
		}
		if !nestingReported && l.hasPrefix("/*") {
			nestingReported = true
			diags = append(diags, Diagnostic{Span: l.spanFrom(start), Message: "lex error: nested block comment"})
		}
		l.advance()
	}
	return Trivia{Kind: TriviaBlockComment, Text: l.textFrom(start), Span: l.spanFrom(start)}, diags
}

// BIRD has no escape sequences, so a backslash is a plain byte; a line break before
// the closing quote ends the literal as unterminated, which keeps the following
// lines lexable.
func (l *configTextLexer) scanString(start Position) (Token, []Diagnostic) {
	l.advance()
	for !l.atEnd() && l.peek() != '"' && l.peek() != '\n' {
		l.advance()
	}
	var diags []Diagnostic
	if l.atEnd() || l.peek() == '\n' {
		diags = append(diags, Diagnostic{Span: l.spanFrom(start), Message: "lex error: unterminated string"})
	} else {
		l.advance()
	}
	return l.token(start, TokenString), diags
}

// Words are tried last so a name that starts with a hex digit, e.g. "f2", stays a
// word.
func (l *configTextLexer) scanValue(start Position) (Token, []Diagnostic) {
	if kind, end, ok := scanAddressAt(l.src, l.pos); ok {
		l.advanceTo(end)
		return l.token(start, kind), nil
	}
	if isDigit(l.peek()) {
		l.scanNumber()
		return l.token(start, TokenNumber), nil
	}
	if isWordByte(l.peek()) {
		return l.scanWord(start), nil
	}
	return l.scanSymbol(start)
}

func (l *configTextLexer) scanNumber() {
	if !l.hasPrefix("0x") && !l.hasPrefix("0X") {
		for !l.atEnd() && isDigit(l.peek()) {
			l.advance()
		}
		return
	}
	l.advanceTo(l.pos + 2)
	for !l.atEnd() && (isDigit(l.peek()) || isHexLetter(l.peek())) {
		l.advance()
	}
}

func (l *configTextLexer) scanWord(start Position) Token {
	for !l.atEnd() && isWordByte(l.peek()) {
		l.advance()
	}
	kind := TokenIdentifier
	if isConfigKeyword(l.textFrom(start)) {
		kind = TokenKeyword
	}
	return l.token(start, kind)
}

// An unclassifiable byte stays a TokenInvalid so it still belongs to a token and
// the file stays reconstructable.
func (l *configTextLexer) scanSymbol(start Position) (Token, []Diagnostic) {
	for _, op := range configOperators {
		if l.hasPrefix(op) {
			l.advanceTo(l.pos + len(op))
			return l.token(start, TokenOperator), nil
		}
	}
	b := l.peek()
	l.advance()
	if kind, ok := symbolKind(b); ok {
		return l.token(start, kind), nil
	}
	return l.token(start, TokenInvalid), []Diagnostic{{
		Span:    l.spanFrom(start),
		Message: fmt.Sprintf("lex error: unknown character %q", string(b)),
	}}
}

func (l *configTextLexer) atEnd() bool             { return l.pos >= len(l.src) }
func (l *configTextLexer) peek() byte              { return l.src[l.pos] }
func (l *configTextLexer) hasPrefix(s string) bool { return strings.HasPrefix(l.src[l.pos:], s) }

func (l *configTextLexer) position() Position {
	return Position{Offset: l.pos, Line: l.line, Column: l.column}
}

func (l *configTextLexer) spanFrom(start Position) Span {
	return Span{File: l.path, Start: start, End: l.position()}
}

func (l *configTextLexer) textFrom(start Position) string {
	return l.src[start.Offset:l.pos]
}

func (l *configTextLexer) token(start Position, kind TokenKind) Token {
	return Token{Kind: kind, Text: l.textFrom(start), Span: l.spanFrom(start)}
}

func (l *configTextLexer) advance() {
	if l.src[l.pos] == '\n' {
		l.line++
		l.column = 1
	} else {
		l.column++
	}
	l.pos++
}

func (l *configTextLexer) advanceTo(end int) {
	for l.pos < end {
		l.advance()
	}
}

// configOperators are the multi-byte operators, matched before the single-byte
// set so "<=" never arrives as "<" then "=".
var configOperators = []string{"!=", "!~", "<=", ">=", "&&", "||", "->", "++", "..", "[=", "=]"}

const configSymbols = "={}:;,.()+*/%<>~[]?!|&-"

func symbolKind(b byte) (TokenKind, bool) {
	if strings.IndexByte(configSymbols, b) < 0 {
		return TokenInvalid, false
	}
	switch b {
	case '{', '}', '(', ')', '[', ']', ';', ',', ':':
		return TokenPunctuation, true
	}
	return TokenOperator, true
}

const addressBytes = "0123456789abcdefABCDEF:."

// scanAddressAt recognizes the address at pos with its optional prefix length and
// range; BIRD allows whitespace between address, "/", length and braces. Without a
// valid address it consumes nothing, which keeps "face" a word and "6/2" a
// division.
func scanAddressAt(src string, pos int) (TokenKind, int, bool) {
	end := pos
	for end < len(src) && strings.IndexByte(addressBytes, src[end]) >= 0 {
		end++
	}
	addr, err := netip.ParseAddr(src[pos:end])
	if err != nil {
		return TokenInvalid, 0, false
	}
	kind := TokenIPv6
	if addr.Is4() {
		kind = TokenIPv4
	}
	lengthEnd, ok := scanPrefixLength(src, end)
	if !ok {
		return kind, end, true
	}
	rangeEnd, ok := scanPrefixRange(src, lengthEnd)
	if !ok {
		return TokenPrefix, lengthEnd, true
	}
	return TokenPrefixRange, rangeEnd, true
}

func scanPrefixLength(src string, from int) (int, bool) {
	i := skipSpace(src, from)
	if i >= len(src) || src[i] != '/' {
		return 0, false
	}
	digitsEnd, ok := scanDigits(src, skipSpace(src, i+1))
	if !ok {
		return 0, false
	}
	return digitsEnd, true
}

// BIRD requires both numbers, so "{24}" is not a range and its brace opens a block.
func scanPrefixRange(src string, from int) (int, bool) {
	i := skipSpace(src, from)
	if i >= len(src) || src[i] != '{' {
		return 0, false
	}
	i = skipSpace(src, i+1)
	afterLow, ok := scanDigits(src, i)
	if !ok {
		return 0, false
	}
	i = skipSpace(src, afterLow)
	if i >= len(src) || src[i] != ',' {
		return 0, false
	}
	afterHigh, ok := scanDigits(src, skipSpace(src, i+1))
	if !ok {
		return 0, false
	}
	i = skipSpace(src, afterHigh)
	if i >= len(src) || src[i] != '}' {
		return 0, false
	}
	return i + 1, true
}

func scanDigits(src string, from int) (int, bool) {
	i := from
	for i < len(src) && isDigit(src[i]) {
		i++
	}
	return i, i > from
}

func skipSpace(src string, from int) int {
	i := from
	for i < len(src) && isSpaceByte(src[i]) {
		i++
	}
	return i
}

func isSpaceByte(b byte) bool { return b == ' ' || b == '\t' || b == '\n' }
func isDigit(b byte) bool     { return b >= '0' && b <= '9' }
func isHexLetter(b byte) bool { return b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' }
func isWordByte(b byte) bool {
	return b == '_' || isDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
