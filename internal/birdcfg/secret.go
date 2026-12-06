package birdcfg

import (
	"fmt"
	"slices"
	"strings"
)

// MaskedSecret is what every masked render writes, so a masked live file still
// compares equal to one.
const MaskedSecret = "********"

// MaskConfigSecrets returns cfg with the literal after `password` (a BGP, OSPF or
// RIP session) and after `secret` (a TCP-AO key) replaced by MaskedSecret.
//
// It rewrites the literals at the spans the lexer found, not their values as text: a
// two-byte secret such as "as" would otherwise mangle every unrelated diff line. An
// error means the text does not lex, and a caller that shows the config to a remote
// reader must then withhold it: an unterminated literal leaves the extent of a
// secret unknown.
func MaskConfigSecrets(cfg string) (string, error) {
	secrets, diagnostics := findConfigSecrets(cfg)
	if len(diagnostics) != 0 {
		return "", secretLexError(diagnostics[0])
	}
	return maskSecretSpans(cfg, secrets), nil
}

// RedactConfigSecrets masks what the lexer read even in a text that does not lex; a
// literal it could not close keeps its missing quote, so a masked render still fails
// `bird -p` where the real config fails.
//
// Use it only where a wrong extent is acceptable; MaskConfigSecrets is the strict form.
func RedactConfigSecrets(cfg string) string {
	// The literals the lexer did read are secrets even in a broken text.
	secrets, _ := findConfigSecrets(cfg)
	return maskSecretSpans(cfg, secrets)
}

// SecretMasker removes the config's session secrets from text without token
// boundaries, such as `bird -p` output. A config that does not lex has no masker;
// see NewSecretMasker.
type SecretMasker struct {
	// values is longest first, so a secret that contains another one is removed in
	// one piece instead of leaving its tail behind.
	values []string
}

// An error means the text does not lex and the caller must withhold it: without the
// secrets to remove, no text derived from the config can be shown.
func NewSecretMasker(cfg string) (*SecretMasker, error) {
	secrets, diagnostics := findConfigSecrets(cfg)
	if len(diagnostics) != 0 {
		return nil, secretLexError(diagnostics[0])
	}
	values := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		values = append(values, secret.value)
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return &SecretMasker{values: values}, nil
}

// Values are replaced, so this is for text without the config's token boundaries.
func (m *SecretMasker) MaskText(text string) string {
	for _, value := range m.values {
		text = strings.ReplaceAll(text, value, MaskedSecret)
	}
	return text
}

// configSecret is one session secret: its value and the byte range of its literal,
// quotes included.
type configSecret struct {
	value string
	start int
	end   int
	// closed is false for a literal the lexer stopped at a line break, whose bytes
	// are the beginning of a secret without its closing quote.
	closed bool
}

// The scan runs on tokens, so the same word in a comment, in a description or as
// the value of another option is not a secret.
func findConfigSecrets(cfg string) ([]configSecret, []Diagnostic) {
	tokens, diagnostics := LexConfigText("bird.conf", cfg)
	var secrets []configSecret
	carries := false
	for _, token := range tokens {
		if token.Kind == TokenString {
			if carries {
				value := strings.TrimSuffix(strings.TrimPrefix(token.Text, `"`), `"`)
				// An empty literal has no value to hide, and masking it would show up
				// as a change on every diff.
				if value != "" {
					secrets = append(secrets, configSecret{
						value:  value,
						start:  token.Span.Start.Offset,
						end:    token.Span.End.Offset,
						closed: len(token.Text) > 1 && strings.HasSuffix(token.Text, `"`),
					})
				}
			}
			carries = false
			continue
		}
		carries = carriesSessionSecret(token.Text)
	}
	return secrets, diagnostics
}

func carriesSessionSecret(key string) bool {
	return key == "password" || key == "secret"
}

// RestoreConfigSecretMasks keeps secret literals server-side when an editor posts
// the masked body. A masked value without a corresponding source literal is invalid.
func RestoreConfigSecretMasks(original, body string) (string, error) {
	before, _ := findConfigSecrets(original)
	after, diagnostics := findConfigSecrets(body)
	if len(diagnostics) != 0 {
		return "", secretLexError(diagnostics[0])
	}
	var out strings.Builder
	last := 0
	for i, secret := range after {
		if secret.value != MaskedSecret {
			continue
		}
		if len(before) != len(after) {
			return "", fmt.Errorf("replace masked secrets explicitly when changing the number of secrets")
		}
		out.WriteString(body[last:secret.start])
		out.WriteString(original[before[i].start:before[i].end])
		last = secret.end
	}
	out.WriteString(body[last:])
	return out.String(), nil
}

// The bytes around each mask stay exactly as written.
func maskSecretSpans(cfg string, secrets []configSecret) string {
	var masked strings.Builder
	masked.Grow(len(cfg))
	last := 0
	for _, secret := range secrets {
		masked.WriteString(cfg[last:secret.start])
		masked.WriteByte('"')
		masked.WriteString(MaskedSecret)
		if secret.closed {
			masked.WriteByte('"')
		}
		last = secret.end
	}
	masked.WriteString(cfg[last:])
	return masked.String()
}

// The first lexical problem is all a caller needs to say why the text is withheld.
func secretLexError(first Diagnostic) error {
	return fmt.Errorf("mask config secrets: the text does not lex, first problem at %s", first)
}
