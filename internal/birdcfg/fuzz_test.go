package birdcfg_test

import (
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// FuzzParseConfig feeds arbitrary text through the lexer and the parser: a
// hand-edited config is the one input birdy does not control, so the parser must not
// panic and the token stream must still rebuild the input exactly, or the writer
// would silently drop bytes.
func FuzzParseConfig(f *testing.F) {
	f.Add("include \"bgp.d/*.conf\";\n")
	f.Add("protocol bgp PEER from tmpl {\n\tlocal as 65000;\n\tipv4;\n}\n")
	f.Add("filter x {\n\tif ( net = 198.51.100.0/24{24,25} ) then reject;\n\telse accept;\n}\n")
	f.Add("function f() -> bool {\n\tcase roa_check(r4, net, bgp_path.last) {\n\t\tROA_VALID:\n\t\t\treturn true;\n\t\telse: { return false; }\n\t}\n}\n")
	f.Add("protocol bgp P {\n\tlocal as 65000;\n\tneighbor 192.0.2.1 as 65001;\n\tipv4 { next hop self; };\n}\n")
	f.Add("log syslog { warning, error };\n")
	f.Add("/* not closed")
	f.Add("protocol x {")
	f.Add("}")
	f.Add("")

	f.Fuzz(func(t *testing.T, src string) {
		tokens, _ := birdcfg.LexConfigText("fuzz.conf", src)
		var rebuilt strings.Builder
		for _, token := range tokens {
			for _, trivia := range token.Leading {
				rebuilt.WriteString(trivia.Text)
			}
			rebuilt.WriteString(token.Text)
		}
		if got := rebuilt.String(); got != src {
			t.Fatalf("token stream rebuilt %q, want %q", got, src)
		}
		birdcfg.ParseFile("fuzz.conf", src)
	})
}
