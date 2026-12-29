package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"quackster/internal/catalog"
	"quackster/internal/web/api"
)

// apiDo makes one API call as the browser would: same Origin header, JSON body.
func (h *harness) apiDo(c *http.Client, method, path, body string) (*http.Response, []byte) {
	h.t.Helper()
	req, err := http.NewRequest(method, h.srv.URL+apiPrefix+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Origin", testOrigin)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return res, data
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return v
}

// TestAPISearchRead is the read half of the smoke: a guest session reaches the
// catalog and gets the generated DTO back as JSON.
func TestAPISearchRead(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	res, data := h.apiDo(guest, "GET", "/room/search?q=queen&show=0", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search: %d %s", res.StatusCode, data)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("private response cacheable: %q", got)
	}
	page := decode[api.SearchResponse](t, data)
	if page.Query != "queen" || page.NextShow != 0 {
		t.Fatalf("page: %+v", page)
	}
	// The fake catalog matches title, artist and album: Queen and "Dancing Queen".
	if len(page.Results) != 2 {
		t.Fatalf("results: %+v", page.Results)
	}
	var found *api.SearchResult
	for i := range page.Results {
		if page.Results[i].TrackID == "f2" {
			found = &page.Results[i]
		}
	}
	if found == nil || found.Title != "Bohemian Rhapsody" || found.Artist != "Queen" || found.DurationMs != 355000 {
		t.Fatalf("rhapsody result: %+v", page.Results)
	}
}

// TestAPIWireShape pins the field names the generated TypeScript mirrors. A
// renamed json tag fails this test as well as the frontend type check.
func TestAPIWireShape(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	_, data := h.apiDo(guest, "GET", "/room/search?q=queen", "")
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"query", "results", "next_show"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("search response lost %q: %s", want, data)
		}
	}
	var hits []map[string]json.RawMessage
	if err := json.Unmarshal(keys["results"], &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatalf("hits: %s", keys["results"])
	}
	for _, want := range []string{"provider", "track_id", "title", "artist", "album", "duration_ms", "cover_url"} {
		if _, ok := hits[0][want]; !ok {
			t.Fatalf("search result lost %q: %s", want, keys["results"])
		}
	}

	_, data = h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`)
	keys = nil
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"entry_id", "title"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("add response lost %q: %s", want, data)
		}
	}
}

// TestAPISearchShortQuery keeps an empty result an array, never null.
func TestAPISearchShortQuery(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	res, data := h.apiDo(guest, "GET", "/room/search?q=a", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("short query: %d", res.StatusCode)
	}
	if !strings.Contains(string(data), `"results":[]`) {
		t.Fatalf("empty results must be an array: %s", data)
	}
}

// denseCatalog fills a page on demand, so paging is tested independently of
// how many songs the fake catalog happens to contain.
type denseCatalog struct{ n int }

func (c denseCatalog) Search(_ context.Context, _ string, limit int) ([]catalog.Track, error) {
	out := make([]catalog.Track, 0, c.n)
	for i := 0; i < c.n && i < limit; i++ {
		out = append(out, catalog.Track{Provider: "test", ID: strconv.Itoa(i), Title: "Track " + strconv.Itoa(i)})
	}
	return out, nil
}

func (c denseCatalog) Lookup(_ context.Context, id string) (catalog.Track, error) {
	return catalog.Track{}, catalog.ErrNotFound
}

type coverCatalog struct{ *catalog.Fake }

func (coverCatalog) Cover(_ context.Context, id string) (catalog.Cover, error) {
	switch id {
	case "good":
		return catalog.Cover{ContentType: "image/jpeg", Data: []byte("jpeg")}, nil
	case "broken":
		return catalog.Cover{}, errors.New("provider exploded")
	}
	return catalog.Cover{}, catalog.ErrNotFound
}

// TestAPICover: covers are for people in the party, and only a real image may
// be kept by the browser.
func TestAPICover(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest, host := h.guest("Ada"), h.host()

	// The fake catalogue has no covers at all.
	if res, _ := h.get(guest, catalog.CoverPath+"good"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("catalogue without covers: %d", res.StatusCode)
	}
	h.ws.SetCatalog(coverCatalog{catalog.NewFake()})
	if res, _ := h.get(h.client(), catalog.CoverPath+"good"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger: %d", res.StatusCode)
	}
	for _, c := range []*http.Client{guest, host} {
		res, body := h.get(c, catalog.CoverPath+"good")
		if res.StatusCode != http.StatusOK || body != "jpeg" || res.Header.Get("Content-Type") != "image/jpeg" ||
			res.Header.Get("Cache-Control") != "private, max-age=86400" {
			t.Fatalf("cover: %d %q %v", res.StatusCode, body, res.Header)
		}
	}
	for id, want := range map[string]int{"other": http.StatusNotFound, "broken": http.StatusBadGateway} {
		res, _ := h.get(guest, catalog.CoverPath+id)
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d, cache %q", id, res.StatusCode, res.Header.Get("Cache-Control"))
		}
	}
}

// TestAPISearchPaging walks the cumulative More cursor to its end: a full page
// offers the next one, a partial page ends the list instead of repeating.
func TestAPISearchPaging(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.ws.SetCatalog(denseCatalog{n: 20})
	guest := h.guest("Ada")

	_, data := h.apiDo(guest, "GET", "/room/search?q=track&show=0", "")
	first := decode[api.SearchResponse](t, data)
	if len(first.Results) != searchPage || first.NextShow != searchPage {
		t.Fatalf("first page: %d results, next %d", len(first.Results), first.NextShow)
	}

	// More re-fetches cumulatively: the same hits plus the next page.
	_, data = h.apiDo(guest, "GET", "/room/search?q=track&show=8", "")
	second := decode[api.SearchResponse](t, data)
	if len(second.Results) != 2*searchPage || second.NextShow != 2*searchPage {
		t.Fatalf("second page: %d results, next %d", len(second.Results), second.NextShow)
	}

	// The last page is partial, so no More is offered.
	_, data = h.apiDo(guest, "GET", "/room/search?q=track&show=16", "")
	last := decode[api.SearchResponse](t, data)
	if len(last.Results) != 20 || last.NextShow != 0 {
		t.Fatalf("last page: %d results, next %d", len(last.Results), last.NextShow)
	}

	// Past the ceiling the cursor is clamped, never a repeating More.
	_, data = h.apiDo(guest, "GET", "/room/search?q=track&show=999", "")
	if clamped := decode[api.SearchResponse](t, data); clamped.NextShow != 0 {
		t.Fatalf("past the ceiling: next %d", clamped.NextShow)
	}
}

// TestAPIAddWrites is the write half of the smoke: a real queue row through the
// store, and the decimal id back to the browser.
// TestGuestBudgetsAreSeparate: guests behind one proxy or router share an
// address, so one busy guest must not lock the others out.
func TestGuestBudgetsAreSeparate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, method, path, body string
		budget                   int
	}{
		{"search", "GET", "/room/search?q=a", "", 60},
		{"request", "POST", "/room/requests", "{}", 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			ada, bob := h.guest("Ada"), h.guest("Bob")
			for i := range tc.budget {
				if res, data := h.apiDo(ada, tc.method, tc.path, tc.body); res.StatusCode == http.StatusTooManyRequests {
					t.Fatalf("attempt %d: %d %s", i, res.StatusCode, data)
				}
			}
			if res, data := h.apiDo(ada, tc.method, tc.path, tc.body); res.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("over budget: %d %s", res.StatusCode, data)
			}
			if res, data := h.apiDo(bob, tc.method, tc.path, tc.body); res.StatusCode == http.StatusTooManyRequests {
				t.Fatalf("other guest is limited: %d %s", res.StatusCode, data)
			}
		})
	}
}

func TestAPIAddWrites(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	res, data := h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("add: %d %s", res.StatusCode, data)
	}
	added := decode[api.AddResponse](t, data)
	if added.Title != "Dancing Queen" {
		t.Fatalf("title: %q", added.Title)
	}
	if added.EntryID == "" || strings.ContainsAny(added.EntryID, "abc") {
		t.Fatalf("entry id is not decimal: %q", added.EntryID)
	}

	p := h.party()
	queue, err := h.store.Queue(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].Title != "Dancing Queen" {
		t.Fatalf("queue: %+v", queue)
	}
}

func TestAPIAddRejections(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	if res, data := h.apiDo(guest, "POST", "/room/requests", `{"track_id":"nope"}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown track: %d %s", res.StatusCode, data)
	} else if got := decode[api.ErrorBody](t, data); got.Code != "unknown_track" {
		t.Fatalf("unknown track code: %q", got.Code)
	}
	if res, _ := h.apiDo(guest, "POST", "/room/requests", `not json`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body: %d", res.StatusCode)
	}
	if res, _ := h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("first add: %d", res.StatusCode)
	}
	res, data := h.apiDo(guest, "POST", "/room/requests", `{"track_id":"f1"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "duplicate_song" {
		t.Fatalf("duplicate code: %q", got.Code)
	}
}

// TestAPIRequiresGuestSession keeps a stranger on 401 with the stable shape,
// instead of the legacy HTML fragment.
func TestAPIRequiresGuestSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stranger := h.client()

	for _, call := range []struct{ method, path, body string }{
		{"GET", "/room/search?q=queen", ""},
		{"POST", "/room/requests", `{"track_id":"f1"}`},
	} {
		res, data := h.apiDo(stranger, call.method, call.path, call.body)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d %s", call.method, call.path, res.StatusCode, data)
		}
		if got := decode[api.ErrorBody](t, data); got.Code != "unauthenticated" || got.Message == "" {
			t.Fatalf("%s %s body: %+v", call.method, call.path, got)
		}
	}
}

// TestAPIRejectsCrossOrigin proves the existing Origin gate answers JSON for
// API mutations instead of the HTML error text.
func TestAPIRejectsCrossOrigin(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	req, err := http.NewRequest("POST", h.srv.URL+apiPrefix+"/room/requests", strings.NewReader(`{"track_id":"f1"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	res, err := guest.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "bad_origin" {
		t.Fatalf("code: %q", got.Code)
	}
}

// TestAPIUnknownRouteIsNotAShell keeps a typo from resolving to HTML.
func TestAPIUnknownRouteIsNotAShell(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.guest("Ada")

	res, data := h.apiDo(guest, "GET", "/room/queue", "")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown api: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "not_found" {
		t.Fatalf("code: %q", got.Code)
	}
}
