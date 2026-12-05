package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// A set entry is copied verbatim into a comma separated list, so comment bytes or a
// byte the lexer reports would break the list that is written. Both set kinds and
// both write paths refuse such an entry instead of printing it.
func TestSetDraftRefusesEntriesWithCommentOrLexError(t *testing.T) {
	const prefixConfig = "define CUSTOMER_NETS = [ 192.0.2.0/24 ];\n"
	const asConfig = "define CUSTOMER_AS = [ 64500 ];\n"
	const noSetConfig = "router id 10.99.0.1;\n"
	const notASetEntry = "the value is not an element of a prefix set or an AS set"

	runRefusalCases(t, []refusalCase{
		{
			name:   "prefix set update with a line comment in the entry",
			files:  birdConf(prefixConfig),
			draft:  configmap.Draft{PrefixSets: []configmap.SetDraft{{Name: "CUSTOMER_NETS", Kind: configmap.ChangeUpdate, Entries: []string{"203.0.113.0/24 # lab"}}}},
			reason: notASetEntry,
		},
		{
			name:   "AS set update with a block comment in the entry",
			files:  birdConf(asConfig),
			draft:  configmap.Draft{ASSets: []configmap.SetDraft{{Name: "CUSTOMER_AS", Kind: configmap.ChangeUpdate, Entries: []string{"64500 /* lab */"}}}},
			reason: notASetEntry,
		},
		{
			name:   "prefix set create with an unterminated comment in the entry",
			files:  birdConf(noSetConfig),
			draft:  configmap.Draft{PrefixSets: []configmap.SetDraft{{Name: "CUSTOMER_NETS", Kind: configmap.ChangeCreate, Entries: []string{"203.0.113.0/24 /* lab"}}}},
			reason: notASetEntry,
		},
		{
			name:   "AS set create with a nested comment in the entry",
			files:  birdConf(noSetConfig),
			draft:  configmap.Draft{ASSets: []configmap.SetDraft{{Name: "CUSTOMER_AS", Kind: configmap.ChangeCreate, Entries: []string{"64500 /* a /* b */"}}}},
			reason: notASetEntry,
		},
	})
}
