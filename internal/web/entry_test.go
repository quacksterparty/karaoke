package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"quackster/internal/web/api"
)

// joinBody builds the JSON the entry client posts.
func joinBody(name string) string {
	body, _ := json.Marshal(api.JoinRequest{Name: name})
	return string(body)
}

func (h *harness) invite() string { return h.party().Invite }

// apiJoin joins through /api/v1 and fails the test unless it worked.
func (h *harness) apiJoin(invite, name string) *http.Client {
	h.t.Helper()
	c := h.client()
	res, data := h.apiDo(c, "POST", "/invites/"+invite+"/join", joinBody(name))
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("api join %s: %d %s", name, res.StatusCode, data)
	}
	return c
}

func TestAPISessionOfAStranger(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	res, data := h.apiDo(h.client(), "GET", "/session", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("session: %d %s", res.StatusCode, data)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("private session cacheable: %q", got)
	}
	view := decode[api.SessionResponse](t, data)
	if view != (api.SessionResponse{}) {
		t.Fatalf("stranger session: %+v", view)
	}
}

// TestAPIInviteChecksValidityAndReuse covers the invite read: a stranger sees
// an unjoined current invite, an unknown one is a stable 404, and a guest that
// already joined is told to go back to the room.
func TestAPIInviteChecksValidityAndReuse(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()

	stranger := h.client()
	res, data := h.apiDo(stranger, "GET", "/invites/"+invite, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("invite: %d %s", res.StatusCode, data)
	}
	if got := decode[api.InviteResponse](t, data); got != (api.InviteResponse{}) {
		t.Fatalf("unjoined invite: %+v", got)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type: %q", got)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("invite cacheable: %q", got)
	}

	res, data = h.apiDo(stranger, "GET", "/invites/not-a-real-invite", "")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("bad invite: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "invalid_invite" || got.Message == "" {
		t.Fatalf("bad invite body: %+v", got)
	}

	guest := h.apiJoin(invite, "Ada")
	res, data = h.apiDo(guest, "GET", "/invites/"+invite, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("joined invite: %d %s", res.StatusCode, data)
	}
	if got := decode[api.InviteResponse](t, data); got != (api.InviteResponse{Joined: true, Name: "Ada"}) {
		t.Fatalf("joined invite: %+v", got)
	}
}

// TestAPIJoinSetsGuestCookie: the API join issues the same HttpOnly guest
// cookie the form does, lands the browser in the room and keeps the token out
// of the JSON.
func TestAPIJoinSetsGuestCookie(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()
	c := h.client()

	res, data := h.apiDo(c, "POST", "/invites/"+invite+"/join", joinBody("Ada"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("join: %d %s", res.StatusCode, data)
	}
	if got := decode[api.SessionResponse](t, data); got != (api.SessionResponse{Guest: true, Name: "Ada"}) {
		t.Fatalf("join session: %+v", got)
	}

	cookie := sessionCookie(t, res, guestCookie)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatalf("guest cookie flags: %+v", cookie)
	}
	if strings.Contains(string(data), cookie.Value) {
		t.Fatalf("the session token leaked into the JSON: %s", data)
	}

	res, body := h.get(c, "/room")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "/assets/") {
		t.Fatalf("room shell after join: %d %s", res.StatusCode, body)
	}
	if state := h.roomState(c); state.Name != "Ada" {
		t.Fatalf("room state after join: %+v", state)
	}
}

// sessionCookie is the one cookie of that name, failing when the response has
// none. A reused session issues no new token, so callers check that separately.
func sessionCookie(t *testing.T, res *http.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", name, res.Cookies())
	return nil
}

// TestAPIJoinReusesTheGuestSession: a browser that already joined stays in the
// room under its first name and gets no second token.
func TestAPIJoinReusesTheGuestSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()
	ada := h.apiJoin(invite, "Ada")

	res, data := h.apiDo(ada, "POST", "/invites/"+invite+"/join", joinBody("Grace"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("rejoin: %d %s", res.StatusCode, data)
	}
	if got := decode[api.SessionResponse](t, data); got != (api.SessionResponse{Guest: true, Name: "Ada"}) {
		t.Fatalf("rejoin kept the wrong name: %+v", got)
	}
	for _, c := range res.Cookies() {
		if c.Name == guestCookie {
			t.Fatal("a rejoin must not mint a second guest session")
		}
	}

	// Ada's name is the one taken; Grace was never created.
	res, data = h.apiDo(h.client(), "POST", "/invites/"+invite+"/join", joinBody("Ada"))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "name_taken" {
		t.Fatalf("duplicate code: %q", got.Code)
	}
}

func TestAPIJoinRejections(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()

	cases := []struct {
		name   string
		invite string
		body   string
		status int
		code   string
	}{
		{"invalid invite", "not-a-real-invite", joinBody("Ada"), http.StatusNotFound, "invalid_invite"},
		{"blank name", invite, joinBody("   "), http.StatusBadRequest, "bad_name"},
		{"long name", invite, joinBody(strings.Repeat("x", 33)), http.StatusBadRequest, "bad_name"},
		{"unknown field", invite, `{"name":"Ada","admin":true}`, http.StatusBadRequest, "bad_request"},
		{"not json", invite, "", http.StatusBadRequest, "bad_request"},
	}
	for _, tc := range cases {
		res, data := h.apiDo(h.client(), "POST", "/invites/"+tc.invite+"/join", tc.body)
		if res.StatusCode != tc.status {
			t.Fatalf("%s: %d %s", tc.name, res.StatusCode, data)
		}
		if got := decode[api.ErrorBody](t, data); got.Code != tc.code || got.Message == "" {
			t.Fatalf("%s body: %+v", tc.name, got)
		}
	}
}

// TestAPIJoinRejectsCrossOrigin keeps the existing Origin gate in front of the
// new write, and no session is created for a refused origin.
func TestAPIJoinRejectsCrossOrigin(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()

	req, err := http.NewRequest("POST", h.srv.URL+apiPrefix+"/invites/"+invite+"/join", strings.NewReader(joinBody("Ada")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin join: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "bad_origin" {
		t.Fatalf("code: %q", got.Code)
	}
}

// TestJoinBudgetIsShared keeps every join attempt on one rate-limit key, so a
// script cannot double its attempts by switching surfaces.
func TestJoinBudgetIsShared(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()
	c := h.client()

	for i := range joinsPerMinute {
		res, data := h.apiDo(c, "POST", "/invites/"+invite+"/join", joinBody("   "))
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("attempt %d: %d %s", i, res.StatusCode, data)
		}
	}
	res, data := h.apiDo(c, "POST", "/invites/"+invite+"/join", joinBody("Ada"))
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("join over budget: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "rate_limited" {
		t.Fatalf("api rate limit code: %q", got.Code)
	}
}

func TestAPIHostLogin(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.client()

	res, data := h.apiDo(c, "POST", "/host/login", `{"secret":"wrong"}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "bad_secret" || got.Message != "Wrong secret." {
		t.Fatalf("wrong secret body: %+v", got)
	}
	for _, cookie := range res.Cookies() {
		if cookie.Name == hostCookie {
			t.Fatal("a wrong secret must not issue a host session")
		}
	}

	res, data = h.apiDo(c, "POST", "/host/login", `{"secret":"s3cret"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", res.StatusCode, data)
	}
	if got := decode[api.SessionResponse](t, data); got != (api.SessionResponse{Host: true}) {
		t.Fatalf("login session: %+v", got)
	}
	if cookie := sessionCookie(t, res, hostCookie); !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("host cookie flags: %+v", cookie)
	}
	if strings.Contains(string(data), "s3cret") {
		t.Fatalf("the host secret leaked into the JSON: %s", data)
	}

	res, body := h.get(c, "/host")
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(body, "<!doctype html>") {
		t.Fatalf("host shell after login: %d %s", res.StatusCode, body)
	}
	if res, data := h.apiDo(c, "GET", "/session", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("session: %d %s", res.StatusCode, data)
	} else if got := decode[api.SessionResponse](t, data); !got.Host {
		t.Fatalf("session lost the host role: %+v", got)
	}
}

func TestAPIHostLoginRejections(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	if res, data := h.apiDo(h.client(), "POST", "/host/login", `not json`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body: %d %s", res.StatusCode, data)
	} else if got := decode[api.ErrorBody](t, data); got.Code != "bad_request" {
		t.Fatalf("bad body code: %q", got.Code)
	}
	if res, data := h.apiDo(h.client(), "POST", "/host/login", `{"secret":"x","extra":1}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field: %d %s", res.StatusCode, data)
	}
}

// TestHostLoginBudgetIsShared holds every host login to the same five tries.
func TestHostLoginBudgetIsShared(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.client()

	for i := range 5 {
		res, data := h.apiDo(c, "POST", "/host/login", `{"secret":"wrong"}`)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i, res.StatusCode, data)
		}
	}
	res, data := h.apiDo(c, "POST", "/host/login", `{"secret":"s3cret"}`)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("sixth api login: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "rate_limited" {
		t.Fatalf("rate limit code: %q", got.Code)
	}
}

// TestAPISessionHoldsBothRoles: one browser can be the host and a guest at
// once, which is what the two independent cookies are for.
func TestAPISessionHoldsBothRoles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	guest := h.apiJoin(h.invite(), "Ada")

	res, data := h.apiDo(guest, "POST", "/host/login", `{"secret":"s3cret"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("host login on the guest browser: %d %s", res.StatusCode, data)
	}
	want := api.SessionResponse{Host: true, Guest: true, Name: "Ada"}
	if got := decode[api.SessionResponse](t, data); got != want {
		t.Fatalf("dual-role login: %+v", got)
	}
	if res, data := h.apiDo(guest, "GET", "/session", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("session: %d %s", res.StatusCode, data)
	} else if got := decode[api.SessionResponse](t, data); got != want {
		t.Fatalf("dual-role session: %+v", got)
	}
	if res, _ := h.get(guest, "/room"); res.StatusCode != http.StatusOK {
		t.Fatalf("the guest place was lost: %d", res.StatusCode)
	}
	if res, _ := h.get(guest, "/host"); res.StatusCode != http.StatusOK {
		t.Fatalf("the host place was lost: %d", res.StatusCode)
	}

	// A different browser holds only the host role.
	host := h.client()
	if res, data := h.apiDo(host, "POST", "/host/login", `{"secret":"s3cret"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("second login: %d %s", res.StatusCode, data)
	} else if got := decode[api.SessionResponse](t, data); got != (api.SessionResponse{Host: true}) {
		t.Fatalf("host-only session: %+v", got)
	}
}

// TestEntryAfterPartyEnd: ending a party expires the old invite and drops the
// guest role, while the host cookie keeps the console.
func TestEntryAfterPartyEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()
	guest := h.apiJoin(invite, "Ada")
	host := h.host()

	if res, data := h.apiDo(host, "POST", "/host/end", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("end party: %d %s", res.StatusCode, data)
	}

	if res, data := h.apiDo(guest, "GET", "/session", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("guest session: %d %s", res.StatusCode, data)
	} else if got := decode[api.SessionResponse](t, data); got.Guest {
		t.Fatalf("the guest role survived the party end: %+v", got)
	}
	res, data := h.apiDo(guest, "GET", "/invites/"+invite, "")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("ended invite: %d %s", res.StatusCode, data)
	}
	if got := decode[api.ErrorBody](t, data); got.Code != "invalid_invite" {
		t.Fatalf("ended invite code: %q", got.Code)
	}
	res, data = h.apiDo(guest, "POST", "/invites/"+invite+"/join", joinBody("Ada"))
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("join with an ended invite: %d %s", res.StatusCode, data)
	}

	if res, data := h.apiDo(host, "GET", "/session", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("host session: %d %s", res.StatusCode, data)
	} else if got := decode[api.SessionResponse](t, data); !got.Host {
		t.Fatalf("the host role should survive: %+v", got)
	}
}

// TestEntryWireShape pins the field names the generated TypeScript mirrors and
// keeps cookie tokens, invite values and the host secret out of every body.
func TestEntryWireShape(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	invite := h.invite()
	c := h.client()

	keys := func(data []byte) map[string]json.RawMessage {
		t.Helper()
		var out map[string]json.RawMessage
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("decode %s: %v", data, err)
		}
		return out
	}
	wantKeys := func(data []byte, want ...string) {
		t.Helper()
		got := keys(data)
		if len(got) != len(want) {
			t.Fatalf("response has %d fields, want %v: %s", len(got), want, data)
		}
		for _, key := range want {
			if _, ok := got[key]; !ok {
				t.Fatalf("response lost %q: %s", key, data)
			}
		}
	}
	noSecrets := func(data []byte, res *http.Response) {
		t.Helper()
		if strings.Contains(string(data), invite) || strings.Contains(string(data), "s3cret") {
			t.Fatalf("entry JSON leaked the invite or the host secret: %s", data)
		}
		for _, cookie := range res.Cookies() {
			if strings.Contains(string(data), cookie.Value) {
				t.Fatalf("entry JSON leaked the %s cookie token: %s", cookie.Name, data)
			}
		}
	}

	res, data := h.apiDo(c, "POST", "/invites/"+invite+"/join", joinBody("Ada"))
	wantKeys(data, "host", "guest", "name")
	noSecrets(data, res)

	res, data = h.apiDo(c, "GET", "/invites/"+invite, "")
	wantKeys(data, "joined", "name")
	noSecrets(data, res)

	res, data = h.apiDo(c, "GET", "/session", "")
	wantKeys(data, "host", "guest", "name")
	noSecrets(data, res)

	res, data = h.apiDo(c, "POST", "/host/login", `{"secret":"s3cret"}`)
	wantKeys(data, "host", "guest", "name")
	noSecrets(data, res)
}
