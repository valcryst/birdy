package web

import (
	"net/http"
	"strings"
	"testing"
)

// The sidebar sub-navigation is markup, but which entry it marks is a page's
// declaration: every page names its entry in Active, and a page that forgets
// leaves the operator without a marker. This crawls one page per entry.
func TestSidebarMarksThePageYouAreOn(t *testing.T) {
	tests := []struct {
		path, group, entry string
	}{
		{"/peers", "Peers", "/peers"},
		{"/peers/new", "Peers", "/peers/new"},
		{"/peers/templates", "Peers", "/peers/templates"},
		{"/peers/templates/new", "Peers", "/peers/templates"},
		{"/policies", "Policies", "/policies"},
		{"/policies/new", "Policies", "/policies/new"},
		{"/library/prefix-sets", "Library", "/library/prefix-sets"},
		{"/library/prefix-sets/new", "Library", "/library/prefix-sets"},
		{"/library/as-sets", "Library", "/library/as-sets"},
		{"/library/as-sets/new", "Library", "/library/as-sets"},
		{"/library/communities", "Library", "/library/communities"},
		{"/library/communities/new", "Library", "/library/communities"},
		{"/library/static-routes", "Library", "/library/static-routes"},
		{"/library/static-routes/new", "Library", "/library/static-routes"},
		{"/changes", "Changes", "/changes"},
		{"/changes/history", "Changes", "/changes/history"},
	}
	env := newTestEnv(t, false)
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := env.do(t, http.MethodGet, tt.path, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s answered %d, want 200", tt.path, rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, `title="`+tt.group+`" class="active"`) {
				t.Errorf("%s does not tint the %s group", tt.path, tt.group)
			}
			subnav := sidebarSubnav(t, body)
			if got := strings.Count(subnav, `aria-current="page"`); got != 1 {
				t.Fatalf("%s marks %d entries as current, want 1: %s", tt.path, got, subnav)
			}
			if !strings.Contains(subnav, `href="`+tt.entry+`" class="active" aria-current="page"`) {
				t.Errorf("%s does not mark %s as the current entry: %s", tt.path, tt.entry, subnav)
			}
		})
	}
}

// A sub-navigation names pages of its own group: /changes belongs to the Changes
// group, so a shortcut there could never be the entry the page is on.
func TestPeersSubnavStaysInsideThePeersGroup(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.do(t, http.MethodGet, "/peers", nil)
	subnav := sidebarSubnav(t, rec.Body.String())
	if strings.Contains(subnav, `href="/changes"`) {
		t.Errorf("the peers sub-navigation links into the changes group: %s", subnav)
	}
}

// sidebarSubnav cuts the open sub-navigation out of a page, so a marker in the
// group links or elsewhere on the page cannot pass for one inside it.
func sidebarSubnav(t *testing.T, body string) string {
	t.Helper()
	const open = `<div class="sidebar-subnav">`
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatal("the sidebar rendered no sub-navigation")
	}
	rest := body[start:]
	end := strings.Index(rest, "</div>")
	if end < 0 {
		t.Fatal("the sidebar sub-navigation is unterminated")
	}
	return rest[:end]
}
