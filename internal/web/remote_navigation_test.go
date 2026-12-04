package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func assertRemoteNavOffered(t *testing.T, body string) {
	t.Helper()
	for _, section := range remoteNavSections() {
		nav := navSection(t, body, section.open)
		for _, href := range section.hrefs {
			if got := strings.Count(nav, `href="`+href+`"`); got != 1 {
				t.Errorf("the %s links to %s %d times, want exactly 1", section.name, href, got)
			}
		}
	}
}

func navSection(t *testing.T, body, open string) string {
	t.Helper()
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatalf("the page has no %s section", open)
	}
	end := strings.Index(body[start:], "</nav>")
	if end < 0 {
		t.Fatalf("%s is never closed", open)
	}
	return body[start : start+end]
}

var anchorHref = regexp.MustCompile(`<a\s[^>]*href="([^"]+)"`)

func anchorLinks(body string) []string {
	var links []string
	for _, m := range anchorHref.FindAllStringSubmatch(body, -1) {
		if strings.HasPrefix(m[1], "/") {
			links = append(links, m[1])
		}
	}
	return links
}

// An unmanaged session may be called "new", "seed" or "templates"; those literal
// /peers routes outrank the wildcard, so a remote dashboard has to link /peer/.
func TestRemoteDashboardLinksSessionNamesToPeerDetail(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	body := env.do(t, http.MethodGet, "/").Body.String()

	if !strings.Contains(body, `href="/peer/remote_v4"`) {
		t.Error("the remote dashboard does not link the session name to /peer/remote_v4")
	}
	if strings.Contains(body, `href="/peers/remote_v4"`) {
		t.Error("the remote dashboard links /peers/remote_v4, a path a session named \"new\" or \"seed\" would shadow with a literal route")
	}
}

func TestLocalDashboardLinksSessionNamesToPeersDetail(t *testing.T) {
	env := newTestEnv(t, false)

	body := env.do(t, http.MethodGet, "/", nil).Body.String()

	if !strings.Contains(body, `href="/peers/edge_v4"`) {
		t.Error("the local dashboard does not link the session name to /peers/edge_v4")
	}
}

func TestRemoteSelectionLinksOnlyServedPages(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	mux := http.NewServeMux()
	for _, route := range registeredMuxRoutes(t) {
		mux.Handle(route.pattern, http.NotFoundHandler())
	}
	served := make(map[string]bool, len(remotePages))
	for _, pattern := range remotePages {
		served[pattern] = true
	}
	for _, path := range []string{"/", "/lg?type=protocol&target=remote_v4", "/timeline", "/peers", "/peers/remote_v4",
		"/policies", "/library/prefix-sets", "/library/as-sets", "/library/communities", "/library/static-routes",
		"/peers/templates", "/rpki", "/bmp", "/changes", "/changes/history"} {
		body := env.do(t, http.MethodGet, path).Body.String()
		links := anchorLinks(body)
		if len(links) == 0 {
			t.Fatalf("%s yielded no links at all", path)
		}
		for _, link := range links {
			u, err := url.Parse(link)
			if err != nil {
				t.Errorf("%s has an unparsable link %q: %v", path, link, err)
				continue
			}
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodGet, u.Path, nil))
			if pattern == "" {
				t.Errorf("%s links to %s, which no route in server.go answers", path, link)
				continue
			}
			if !served[pattern] {
				t.Errorf("%s links to %s, which the mux ranks as %q; no remotePages row serves that", path, link, pattern)
			}
		}
	}
}

// Spelled out by hand: deriving these from remotePages would let a row that loses its nav key shrink the expectation and the menu together.
var (
	remoteSidebarHrefs = []string{"/", "/bmp", "/changes", "/lg", "/library/prefix-sets", "/peers", "/policies", "/rpki", "/timeline"}
	remotePaletteHrefs = []string{"/", "/changes", "/lg", "/library/prefix-sets", "/peers", "/peers/templates", "/policies", "/timeline"}
)

type navSectionUnderTest struct {
	name  string
	open  string
	hrefs []string
}

func remoteNavSections() []navSectionUnderTest {
	return []navSectionUnderTest{
		{name: "sidebar", open: `<nav class="sidebar-nav">`, hrefs: remoteSidebarHrefs},
		{name: "command palette", open: `<nav class="command-list">`, hrefs: remotePaletteHrefs},
	}
}

func TestRemoteSelectionPinsRemoteNavigation(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, page := range []struct{ name, path string }{
		{"dashboard", "/"},
		{"looking glass", "/lg?type=protocol&target=remote_v4"},
		{"timeline", "/timeline"},
		{"peers list", "/peers"},
		{"peer detail", "/peers/remote_v4"},
		{"peer neighbor page", "/peers/remote_v4/edit"},
		{"peer templates", "/peers/templates"},
		{"rpki", "/rpki"},
		{"bmp", "/bmp"},
		{"changes", "/changes"},
		{"apply history", "/changes/history"},
	} {
		t.Run(page.name, func(t *testing.T) {
			body := env.do(t, http.MethodGet, page.path).Body.String()
			for _, section := range remoteNavSections() {
				got := anchorLinks(navSection(t, body, section.open))
				slices.Sort(got)
				if !slices.Equal(got, section.hrefs) {
					t.Errorf("the %s offers %v, want exactly %v", section.name, got, section.hrefs)
				}
			}
			if got := strings.Count(body, `href="/instances/select?id=0"`); got != 1 {
				t.Errorf("%s has %d ways back to the local instance, want exactly 1", page.path, got)
			}
		})
	}
}

func TestRemoteSidebarFollowsTableRows(t *testing.T) {
	original := remotePages
	t.Cleanup(func() { remotePages = original })
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	pages := []struct{ name, path string }{
		{"dashboard", "/"},
		{"timeline", "/timeline"},
		{"peers list", "/peers"},
		{"peer detail", "/peers/remote_v4"},
	}
	check := func(t *testing.T, want bool) {
		t.Helper()
		for _, page := range pages {
			body := env.do(t, http.MethodGet, page.path).Body.String()
			sidebar := navSection(t, body, `<nav class="sidebar-nav">`)
			for _, href := range []string{`href="/rpki"`, `href="/bmp"`} {
				if got := strings.Contains(sidebar, href); got != want {
					t.Errorf("the sidebar on %s offers %s: %v, want %v", page.path, href, got, want)
				}
			}
			if !strings.Contains(sidebar, `href="/lg"`) {
				t.Errorf("the sidebar on %s does not offer the looking glass", page.path)
			}
			if got := strings.Contains(body, ">Protect</div>"); got != want {
				t.Errorf("the sidebar on %s shows the Protect label: %v, want %v", page.path, got, want)
			}
			palette := navSection(t, body, `<nav class="command-list">`)
			if !strings.Contains(palette, `href="/lg"`) {
				t.Errorf("the command palette on %s does not offer the looking glass", page.path)
			}
		}
	}

	check(t, true)

	remotePages = slices.DeleteFunc(slices.Clone(original), func(pattern string) bool {
		return pattern == "GET /rpki" || pattern == "GET /bmp"
	})
	check(t, false)
	remotePages = slices.Clone(original)
	check(t, true)

	for _, page := range []struct{ active, parent, child string }{
		{"policies", `href="/policies"`, `href="/policies/new"`},
		{"library", `href="/library/prefix-sets"`, `href="/library/as-sets"`},
	} {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "sidebar", DashboardView{Active: page.active, InstanceRemote: true}); err != nil {
			t.Fatalf("render the %s sidebar: %v", page.active, err)
		}
		html := buf.String()
		if !strings.Contains(html, page.parent) {
			t.Errorf("the %s sidebar does not offer %s although remotePages has a row for it", page.active, page.parent)
		}
		if strings.Contains(html, page.child) {
			t.Errorf("the %s sidebar offers %s, a local-only write behind a shared parent", page.active, page.child)
		}
	}

	remotePages = slices.Clone(original)
	check(t, true)
}

func TestRemoteLinkGateFollowsOneDestination(t *testing.T) {
	original := remotePages
	t.Cleanup(func() { remotePages = original })
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, tc := range []struct{ name, dropped, hidden, kept string }{
		{name: "peers row removed", dropped: "GET /peers", hidden: `href="/peers"`, kept: `href="/policies"`},
		{name: "policies row removed", dropped: "GET /policies", hidden: `href="/policies"`, kept: `href="/peers"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remotePages = slices.DeleteFunc(slices.Clone(original), func(pattern string) bool { return pattern == tc.dropped })
			body := env.do(t, http.MethodGet, "/timeline").Body.String()
			for _, section := range []struct{ name, open string }{
				{"sidebar", `<nav class="sidebar-nav">`},
				{"command palette", `<nav class="command-list">`},
			} {
				nav := navSection(t, body, section.open)
				if strings.Contains(nav, tc.hidden) {
					t.Errorf("the %s on a remote page still offers %s after its row was removed", section.name, tc.hidden)
				}
				if got := strings.Count(nav, tc.kept); got != 1 {
					t.Errorf("the %s links to %s %d times, want exactly 1", section.name, tc.kept, got)
				}
			}
		})
	}
}

func TestRemoteSelectionKeepsLocalNavigation(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	body := env.send(t, http.MethodGet, "/", 0).Body.String()
	for _, want := range []string{`href="/settings"`, `href="/lg"`, `href="/policies"`, `href="/changes"`, `href="/library/prefix-sets"`, `href="/rpki"`, `href="/bmp"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the local view lost %s", want)
		}
	}
}

var libraryTabs = []string{"/library/prefix-sets", "/library/as-sets", "/library/communities", "/library/static-routes"}

func subnavSection(t *testing.T, body string) string {
	t.Helper()
	const open = `<div class="subnav">`
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatalf("the page has no %s strip", open)
	}
	end := strings.Index(body[start:], "</div>")
	if end < 0 {
		t.Fatalf("%s is never closed", open)
	}
	return body[start : start+end]
}

func TestRemoteLibraryPagesPinTheLibraryTabs(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, page := range libraryTabs {
		t.Run(page, func(t *testing.T) {
			nav := subnavSection(t, env.do(t, http.MethodGet, page).Body.String())
			for _, tab := range libraryTabs {
				if got := strings.Count(nav, `href="`+tab+`"`); got != 1 {
					t.Errorf("the tab strip links to %s %d times, want exactly 1", tab, got)
				}
			}
			if got := strings.Count(nav, `class="active"`); got != 1 {
				t.Errorf("the tab strip marks %d tabs open, want exactly 1", got)
			}
			if want := `href="` + page + `" class="active"`; !strings.Contains(nav, want) {
				t.Errorf("the tab strip does not mark %s open: %s", page, nav)
			}
		})
	}
}

var templateGate = regexp.MustCompile(`remoteLink [^"{}]*"([^"]*)"`)

func TestRemoteLinkGatesMatchTheirAnchor(t *testing.T) {
	templates, err := filepath.Glob("templates/*.html")
	if err != nil || len(templates) == 0 {
		t.Fatalf("no templates found: %v", err)
	}
	linked := map[string]bool{}
	contents := make(map[string]string, len(templates))
	for _, file := range templates {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		contents[file] = string(src)
		for _, m := range anchorHref.FindAllStringSubmatch(contents[file], -1) {
			linked[m[1]] = true
		}
	}

	gates := 0
	for _, file := range templates {
		for i, line := range strings.Split(contents[file], "\n") {
			for _, m := range templateGate.FindAllStringSubmatch(line, -1) {
				gates++
				path := m[1]
				// The gate names the mux path while an anchor may carry a query, so compare the parsed path.
				if strings.Contains(line, "<a ") && !lineAnchorsPath(t, line, path) {
					t.Errorf("%s:%d gates %q, but no anchor on that line links there", file, i+1, path)
				}
				if !linked[path] {
					t.Errorf("%s:%d gates %q, which no template links to", file, i+1, path)
				}
			}
		}
	}
	if gates == 0 {
		t.Fatal("no remoteLink gate was found: the check proved nothing")
	}
}

func lineAnchorsPath(t *testing.T, line, want string) bool {
	t.Helper()
	for _, m := range anchorHref.FindAllStringSubmatch(line, -1) {
		u, err := url.Parse(m[1])
		if err != nil {
			t.Errorf("unparsable anchor target %q: %v", m[1], err)
			continue
		}
		if u.Path == want {
			return true
		}
	}
	return false
}
