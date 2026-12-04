package web

import (
	"strings"
	"testing"
)

// The scanner reads the cli statements of a logical config without parsing the rest
// of a rendered file, which uses constructs the parser may not know yet.
func TestControlSocketDeclsInText(t *testing.T) {
	const config = `# cli "/tmp/commented-out.ctl";
/* cli "/tmp/block-comment.ctl"; */
router id 10.0.0.1;
cli "/run/birdy/bird.ctl" { restrict; };
filter example {
  if net = 10.0.0.0/8 then reject "cli /tmp/not-a-socket";
}
cli "/run/birdy/second.ctl";
`

	decls, err := controlSocketDeclsInText("bird.conf", config)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := []controlSocketDecl{{Path: "/run/birdy/bird.ctl", Restricted: true}, {Path: "/run/birdy/second.ctl"}}
	if len(decls) != len(want) {
		t.Fatalf("declarations = %+v, want %+v", decls, want)
	}
	for i := range want {
		if decls[i] != want[i] {
			t.Errorf("declaration %d = %+v, want %+v", i, decls[i], want[i])
		}
	}
}

// A config the scanner cannot read must fail the check: no declarations would read
// as "the socket was never declared" and let a write through.
func TestControlSocketDeclsInTextRefusesBrokenInput(t *testing.T) {
	for name, config := range map[string]string{
		"string":  "cli \"/run/birdy/bird.ctl;\n",
		"comment": "cli \"/run/birdy/bird.ctl\"; /* never closed\n",
		"block":   "cli \"/run/birdy/bird.ctl\" {\n  restrict;\n",
	} {
		if _, err := controlSocketDeclsInText("bird.conf", config); err == nil {
			t.Errorf("%s: an unterminated %s must be reported", name, name)
		}
	}
}

// The write block protects the socket birdy configures BIRD through: removing,
// renaming or restricting it is refused, and a config that never declared it keeps a
// candidate that declares none.
func TestCheckControlSocketWrite(t *testing.T) {
	writable := []controlSocketDecl{{Path: "/run/birdy/bird.ctl"}}
	restricted := []controlSocketDecl{{Path: "/run/birdy/bird.ctl", Restricted: true}}
	renamed := []controlSocketDecl{{Path: "/run/birdy/other.ctl"}}
	var none []controlSocketDecl

	for _, tc := range []struct {
		name      string
		current   []controlSocketDecl
		candidate []controlSocketDecl
		want      string
	}{
		{name: "kept", current: writable, candidate: writable},
		{name: "restricted", current: writable, candidate: restricted, want: "sets restrict"},
		{name: "removed", current: writable, candidate: none, want: "no longer declares"},
		{name: "renamed", current: writable, candidate: renamed, want: "no longer declares"},
		{name: "never declared", current: none, candidate: none},
		{name: "added writable", current: none, candidate: writable},
	} {
		err := checkControlSocketWrite("/run/birdy/bird.ctl", tc.current, tc.candidate)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected refusal: %v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", tc.name, err, tc.want)
		}
	}
	if err := checkControlSocketWrite("", writable, restricted); err != nil {
		t.Errorf("without a configured socket there is nothing to protect: %v", err)
	}
}
