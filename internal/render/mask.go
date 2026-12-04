package render

import "github.com/floreabogdan/birdy/internal/birdcfg"

// MaskPasswords replaces every session secret of a bird.conf with
// birdcfg.MaskedSecret: the string literal after `password` in a BGP, OSPF or RIP
// session, and after `secret` in a TCP-AO key, wherever it sits. The raw block is
// free text, and BIRD does not care whether an option starts a line.
//
// It exists so the Changes screen can diff the running config against a candidate
// without the running config's secrets ever reaching the browser, and so an
// unchanged secret does not show up as a change on every render. The cost is that
// a secret *value* change is invisible in the diff.
//
// The scan runs on birdcfg's lexer, because matching a pattern cannot tell the
// keyword from the same word inside a string or a comment. Comments are left as
// they are: the renderer writes free-text descriptions into `#` comments unmasked,
// and a masked live file must stay byte-identical to a masked render.
//
// The masking stays best-effort on a text that does not lex: the literal the lexer
// could not close is masked up to the line break and keeps its missing quote, so
// `bird -p` on a masked render still fails where the real config fails. Text that a
// remote reader sees needs birdcfg.MaskConfigSecrets, which refuses it instead.
func MaskPasswords(cfg string) string {
	return birdcfg.RedactConfigSecrets(cfg)
}
