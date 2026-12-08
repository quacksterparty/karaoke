package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestShellServesCanonicalRoutes: the built shell answers every page route and
// its assets, so a reload or a shared link works without an SPA fallback.
func TestShellServesCanonicalRoutes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.party().Invite
	guest := h.guest("Ada")
	host := h.host()

	for _, path := range []string{"/join/" + invite, "/host"} {
		res, body := h.get(h.client(), path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		if !strings.Contains(body, "/assets/app.js") {
			t.Fatalf("%s lost its entry script: %s", path, body)
		}
		if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("%s content type: %q", path, got)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s cache: %q", path, got)
		}
	}
	// The guarded routes answer the shell too, for a browser that holds the role.
	for _, path := range []string{"/room", "/stage"} {
		c := guest
		if path == "/stage" {
			c = host
		}
		res, body := h.get(c, path)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, "/assets/app.js") {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
	}

	res, body := h.get(h.client(), "/assets/app.js")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("asset: %d", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Fatalf("asset content type: %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("hashed asset cache: %q", got)
	}
	if body != "export {};" {
		t.Fatalf("asset body: %q", body)
	}
}

// TestShellUnknownPathIs404: an unknown path is not a shell fallback.
func TestShellUnknownPathIs404(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if res, _ := h.get(h.client(), "/nope"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path: %d", res.StatusCode)
	}
	for _, path := range []string{"/assets/nope.js", "/assets/"} {
		res, _ := h.get(h.client(), path)
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s cache: %q", path, got)
		}
	}
}

// TestShellRootRedirects keeps the one navigation the app does not own.
func TestShellRootRedirects(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	res, _ := h.get(h.client(), "/")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("bare root: %d", res.StatusCode)
	}
	if got := res.Header.Get("Location"); got != "/host" {
		t.Fatalf("stranger root location: %q", got)
	}
	guest := h.guest("Ada")
	res, _ = h.get(guest, "/")
	if got := res.Header.Get("Location"); got != "/room" {
		t.Fatalf("guest root location: %q", got)
	}
}

// TestShellNotBuiltRefuses: a checkout that never ran the frontend build must
// not serve an empty shell as success.
func TestShellNotBuiltRefuses(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.useApp(nil)

	res, body := h.get(h.client(), "/host")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unbuilt app: %d", res.StatusCode)
	}
	if !strings.Contains(body, "just build") {
		t.Fatalf("no hint how to build: %s", body)
	}
	if res, _ := h.get(h.client(), "/room"); res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unbuilt guarded route: %d", res.StatusCode)
	}
	if res, _ := h.get(h.client(), "/assets/app.js"); res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unbuilt asset: %d", res.StatusCode)
	}
}
