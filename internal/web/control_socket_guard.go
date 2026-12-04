package web

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// controlSocketDecl is one control socket a config declares with a cli statement.
// Restricted is BIRD's "restrict", which keeps the socket readable but turns every
// configure command away.
type controlSocketDecl struct {
	Path       string
	Restricted bool
}

func (s *Server) controlSocketPath(settingsPath string) string {
	if client, ok := s.client.(interface{ ControlSocketPath() string }); ok {
		return client.ControlSocketPath()
	}
	return settingsPath
}

// checkControlSocketWrite is the write block that protects the socket birdy
// configures BIRD through. A candidate that removes the socket's cli declaration,
// renames it, or restricts it makes every later configure, confirm and rollback
// fail, so it is refused before the first file is written and no risk
// acknowledgment can override it.
//
// The block applies in both modes and in every apply that replaces files, which is
// what makes the first native apply after a mode switch safe: a config that drops
// the socket the running daemon was started with is just as fatal there.
//
// current and candidate are the cli declarations of the config in force and of the
// candidate, both read from their logical text.
func checkControlSocketWrite(socketPath string, current, candidate []controlSocketDecl) error {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return nil
	}
	want := filepath.Clean(socketPath)
	kept := false
	for _, decl := range candidate {
		if filepath.Clean(decl.Path) != want {
			continue
		}
		if decl.Restricted {
			return fmt.Errorf("the config sets restrict on the control socket birdy writes through (%s)", want)
		}
		kept = true
	}
	if kept {
		return nil
	}
	for _, decl := range current {
		if filepath.Clean(decl.Path) == want {
			return fmt.Errorf("the config no longer declares the control socket birdy writes through (%s)", want)
		}
	}
	return nil
}

// nativeControlSocketCheck reads the cli declarations of the config on disk and of a
// rendered candidate and applies the write block.
func (s *Server) nativeControlSocketCheck(candidateText string) error {
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return fmt.Errorf("read the control socket path: %w", err)
	}
	current, err := s.currentControlSockets()
	if err != nil {
		return err
	}
	candidate, err := controlSocketDeclsInText(s.birdConfPath, candidateText)
	if err != nil {
		return err
	}
	return checkControlSocketWrite(s.controlSocketPath(settings.BirdSocketPath), current, candidate)
}

// currentControlSockets reads the cli declarations of the config on disk. birdy's
// own layout is read from its reconstructed logical text, which already has every
// birdy.d include spliced in. A hand-written config keeps its includes, and a socket
// declared in one of them would otherwise look like a socket that was never there,
// which is exactly the first-native-apply-after-a-switch case: that one is read from
// the include tree.
//
// A config the include tree cannot read is refused instead of guessed at: a file
// that failed to load could have declared the socket, and a missing declaration
// reads as "there was none".
func (s *Server) currentControlSockets() ([]controlSocketDecl, error) {
	live, exists, err := s.readLogicalConfig()
	if err != nil {
		return nil, fmt.Errorf("read the config to verify the control socket: %w", err)
	}
	if !exists {
		return nil, nil
	}
	if !includeRe.MatchString(live) {
		return controlSocketDeclsInText(s.birdConfPath, live)
	}
	return s.controlSocketsOfIncludeTree()
}

// controlSocketsOfIncludeTree resolves a hand-written config's includes and reads the
// cli declarations of every file BIRD would load. It needs the tree only for the
// paths, never for the statements: the parser's diagnostics on constructs it does not
// model must not decide whether the socket was declared.
func (s *Server) controlSocketsOfIncludeTree() ([]controlSocketDecl, error) {
	entry := filepath.Clean(s.birdConfPath)
	parsed := birdcfg.ParseConfigTree(adaptiveRoot, entry)
	if parsed.Root == nil || len(parsed.Files) == 0 {
		return nil, fmt.Errorf("birdy cannot read %s to verify the control socket", entry)
	}
	var out []controlSocketDecl
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		decls, err := controlSocketDeclsInText(file.Source.Path, file.Source.Text)
		if err != nil {
			return nil, err
		}
		out = append(out, decls...)
	}
	return out, nil
}

// controlSocketDeclsInText scans a logical config for its cli declarations. It reads
// the text rather than the parse tree because it must also work on a rendered
// config, whose remaining statements the parser may not know yet; the cli statement
// itself is lexical enough to read on its own. A declaration is only recognised at
// brace depth zero, so a "cli" inside a filter body is not mistaken for one.
//
// An unterminated comment, string or cli block is an error: silently returning no
// declaration would read as "the socket was never declared" and let a write through.
func controlSocketDeclsInText(path, text string) ([]controlSocketDecl, error) {
	scanner := &cliScanner{path: path, text: text}
	var out []controlSocketDecl
	depth := 0
	for {
		token, err := scanner.next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch token {
		case "{":
			depth++
		case "}":
			if depth > 0 {
				depth--
			}
		case "cli":
			if depth != 0 {
				continue
			}
			decl, ok, err := scanner.readCLI()
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, decl)
			}
		}
	}
}

// cliScanner walks a config's bytes as BIRD reads them: comments and quoted strings
// are single tokens, and braces and semicolons stand alone.
type cliScanner struct {
	path string
	text string
	at   int
}

// next returns the next token, or io.EOF once the text is consumed.
func (s *cliScanner) next() (string, error) {
	if err := s.skipTrivia(); err != nil {
		return "", err
	}
	if s.at >= len(s.text) {
		return "", io.EOF
	}
	switch c := s.text[s.at]; {
	case c == '"':
		return s.readQuoted()
	case c == '{' || c == '}' || c == ';' || c == ',':
		s.at++
		return string(c), nil
	}
	return s.readWord(), nil
}

// skipTrivia advances past whitespace, # line comments and /* block comments. An
// unterminated block comment is an error, not the end of the file.
func (s *cliScanner) skipTrivia() error {
	for s.at < len(s.text) {
		c := s.text[s.at]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			s.at++
		case c == '#':
			end := strings.IndexByte(s.text[s.at:], '\n')
			if end < 0 {
				s.at = len(s.text)
				return nil
			}
			s.at += end + 1
		case c == '/' && s.at+1 < len(s.text) && s.text[s.at+1] == '*':
			end := strings.Index(s.text[s.at+2:], "*/")
			if end < 0 {
				return fmt.Errorf("%s: unterminated block comment at byte %d", s.path, s.at)
			}
			s.at += end + 4
		default:
			return nil
		}
	}
	return nil
}

// readQuoted reads one string literal, quotes included. BIRD strings have no escape
// sequences, so the next quote closes it.
func (s *cliScanner) readQuoted() (string, error) {
	start := s.at
	s.at++ // opening quote
	end := strings.IndexByte(s.text[s.at:], '"')
	if end < 0 {
		return "", fmt.Errorf("%s: unterminated string at byte %d", s.path, start)
	}
	s.at += end + 1
	return s.text[start:s.at], nil
}

// readWord reads one bare word, which ends at whitespace or at a punctuation token.
func (s *cliScanner) readWord() string {
	start := s.at
	for s.at < len(s.text) {
		c := s.text[s.at]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '{' || c == '}' || c == ';' || c == ',' {
			break
		}
		s.at++
	}
	return s.text[start:s.at]
}

// readCLI reads the path and the option block that follow a cli keyword. A "cli"
// that is not followed by a quoted path is not a declaration and yields ok=false.
func (s *cliScanner) readCLI() (controlSocketDecl, bool, error) {
	token, err := s.next()
	if errors.Is(err, io.EOF) {
		return controlSocketDecl{}, false, nil
	}
	if err != nil {
		return controlSocketDecl{}, false, err
	}
	if !strings.HasPrefix(token, `"`) {
		return controlSocketDecl{}, false, nil
	}
	decl := controlSocketDecl{Path: strings.Trim(token, `"`)}
	token, err = s.next()
	if errors.Is(err, io.EOF) {
		return decl, true, nil
	}
	if err != nil {
		return controlSocketDecl{}, false, err
	}
	switch token {
	case ";":
		return decl, true, nil
	case "{":
	default:
		return controlSocketDecl{}, false, fmt.Errorf("%s: unexpected %q in a cli statement", s.path, token)
	}
	return s.readCLIOptions(decl)
}

// readCLIOptions reads a cli block up to its closing brace. Only "restrict" changes
// what birdy can do with the socket; every other option is read and ignored.
func (s *cliScanner) readCLIOptions(decl controlSocketDecl) (controlSocketDecl, bool, error) {
	for {
		token, err := s.next()
		if errors.Is(err, io.EOF) {
			return controlSocketDecl{}, false, fmt.Errorf("%s: unterminated cli block", s.path)
		}
		if err != nil {
			return controlSocketDecl{}, false, err
		}
		switch token {
		case "}":
			return decl, true, nil
		case "restrict":
			decl.Restricted = true
		}
	}
}
