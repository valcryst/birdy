package birdcfg_test

import (
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// A secret is replaced where its literal stands, not by value: a two-byte password
// would otherwise rewrite every line that happens to contain those bytes.
func TestMaskConfigSecretsReplacesOnlyTheSecretLiterals(t *testing.T) {
	const cfg = `protocol bgp PEER {
	local as 65001;
	description "as";
	password "as";
	authentication ao;
	keys { key { send id 1; recv id 2; secret "ao"; }; };
}
`
	const want = `protocol bgp PEER {
	local as 65001;
	description "as";
	password "********";
	authentication ao;
	keys { key { send id 1; recv id 2; secret "********"; }; };
}
`
	got, err := birdcfg.MaskConfigSecrets(cfg)
	if err != nil {
		t.Fatalf("MaskConfigSecrets: %v", err)
	}
	if got != want {
		t.Errorf("MaskConfigSecrets:\n%s\nwant:\n%s", got, want)
	}
}

// A literal the lexer could not close leaves the extent of a secret unknown, so the
// strict path returns no text at all.
func TestMaskConfigSecretsRefusesTextThatDoesNotLex(t *testing.T) {
	got, err := birdcfg.MaskConfigSecrets("protocol bgp PEER {\n  password \"s3cret-value;\n}\n")
	if err == nil || !strings.HasPrefix(err.Error(), "mask config secrets: ") {
		t.Fatalf("MaskConfigSecrets error = %v, want a mask config secrets error", err)
	}
	if got != "" {
		t.Errorf("MaskConfigSecrets returned %q, want no text", got)
	}
}
