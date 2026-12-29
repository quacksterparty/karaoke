import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  addRequest,
  boostRequest,
  describeEntryError,
  endHostParty,
  getHostOutputs,
  getHostState,
  getInvite,
  getRoomState,
  getSession,
  hostLogin,
  isAbortError,
  joinParty,
  pasteLyrics,
  pauseHost,
  playHost,
  removeHostEntry,
  getStageState,
  saveStageQR,
  searchSongs,
  selectHostOutput,
  skipHost,
  startHostParty,
  stepLyricLine,
} from "./api";
import type {
  AddResponse,
  HostState,
  InviteResponse,
  NowLyrics,
  OutputsResponse,
  QueueEntry,
  RoomState,
  SearchResponse,
  SessionResponse,
  StageState,
} from "./api-types";

type Call = { url: string; init: RequestInit | undefined };

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json; charset=utf-8" },
  });
}

/** stubFetch records what the transport sent and answers with `reply`. */
function stubFetch(reply: () => Promise<Response>): Call[] {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    calls.push({ url: String(input), init });
    return reply();
  });
  return calls;
}

async function apiError(run: () => Promise<unknown>): Promise<ApiError> {
  try {
    await run();
  } catch (err) {
    if (err instanceof ApiError) {
      return err;
    }
    throw err;
  }
  throw new Error("expected the call to fail");
}

const page: SearchResponse = {
  query: "queen",
  results: [
    {
      provider: "fake",
      track_id: "f2",
      title: "Bohemian Rhapsody",
      artist: "Queen",
      album: "A Night at the Opera",
      duration_ms: 355000,
      cover_url: "",
    },
  ],
  next_show: 0,
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("searchSongs", () => {
  it("sends the query and page on the versioned path with cookie credentials", async () => {
    const calls = stubFetch(async () => jsonResponse(page));

    await expect(searchSongs("queen", 0)).resolves.toEqual(page);

    expect(calls).toHaveLength(1);
    expect(calls[0]?.url).toBe("/api/v1/room/search?q=queen&show=0");
    expect(calls[0]?.init?.method).toBe("GET");
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("rejects a success body that is not the generated shape", async () => {
    stubFetch(async () => jsonResponse({ query: "queen", results: "none", next_show: 0 }));

    const err = await apiError(() => searchSongs("queen", 0));

    expect(err.code).toBe("bad_response");
    expect(err.status).toBe(200);
  });

  it("narrows each nested result instead of trusting the array", async () => {
    // One hit missing its title: an Array<unknown> must not pass as a page.
    stubFetch(async () => jsonResponse({ query: "queen", results: [{ track_id: "f2" }], next_show: 0 }));
    expect((await apiError(() => searchSongs("queen", 0))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ query: "queen", results: [null], next_show: 0 }));
    expect((await apiError(() => searchSongs("queen", 0))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ query: "queen", results: [{ ...page.results[0], duration_ms: "355" }], next_show: 0 }));
    expect((await apiError(() => searchSongs("queen", 0))).code).toBe("bad_response");
  });

  it("forwards an AbortSignal and does not report an abort as an outage", async () => {
    const controller = new AbortController();
    const calls = stubFetch(async () => {
      controller.abort();
      throw new DOMException("The operation was aborted.", "AbortError");
    });

    const err = await apiError(() => searchSongs("queen", 0, controller.signal));

    expect(calls[0]?.init?.signal).toBe(controller.signal);
    expect(err.code).toBe("aborted");
    expect(err.status).toBe(0);
    expect(err.code).not.toBe("network");
  });
});

describe("addRequest", () => {
  it("posts the track id as JSON and returns the decimal entry id", async () => {
    const body: AddResponse = { entry_id: "42", title: "Bohemian Rhapsody" };
    const calls = stubFetch(async () => jsonResponse(body));

    await expect(addRequest("f2")).resolves.toEqual(body);

    expect(calls[0]?.url).toBe("/api/v1/room/requests");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ track_id: "f2" }));
    const headers = calls[0]?.init?.headers;
    expect(headers).toMatchObject({ "content-type": "application/json" });
  });

  it("keeps the server's stable error code and message", async () => {
    stubFetch(async () =>
      jsonResponse({ code: "duplicate_song", message: "That song is already in the queue." }, 409),
    );

    const err = await apiError(() => addRequest("f2"));

    expect(err.status).toBe(409);
    expect(err.code).toBe("duplicate_song");
    expect(err.message).toBe("That song is already in the queue.");
  });

  it("reports a missing session as unauthenticated", async () => {
    stubFetch(async () =>
      jsonResponse({ code: "unauthenticated", message: "Open your party invite link." }, 401),
    );

    const err = await apiError(() => addRequest("f2"));

    expect(err.status).toBe(401);
    expect(err.code).toBe("unauthenticated");
  });
});

describe("transport failures", () => {
  it("turns an HTML error page into an explicit bad_response", async () => {
    stubFetch(async () => new Response("<h1>502</h1>", { status: 502, headers: { "content-type": "text/html" } }));

    const err = await apiError(() => searchSongs("queen", 0));

    expect(err.status).toBe(502);
    expect(err.code).toBe("bad_response");
  });

  it("turns a refused connection into status 0 and the network code", async () => {
    stubFetch(async () => {
      throw new TypeError("Failed to fetch");
    });

    const err = await apiError(() => searchSongs("queen", 0));

    expect(err.status).toBe(0);
    expect(err.code).toBe("network");
  });

  it("turns a non-JSON success into bad_response", async () => {
    stubFetch(async () => new Response("<html></html>", { status: 200, headers: { "content-type": "text/html" } }));

    const err = await apiError(() => searchSongs("queen", 0));

    expect(err.code).toBe("bad_response");
  });
});

describe("getSession", () => {
  it("reports invalid JSON as bad_response", async () => {
    stubFetch(async () => new Response("{", { headers: { "content-type": "application/json" } }));

    const err = await apiError(getSession);

    expect(err.code).toBe("bad_response");
    expect(err.status).toBe(200);
  });

  it("reads both roles from the same-origin session route", async () => {
    const session: SessionResponse = { host: true, guest: true, name: "Ada" };
    const calls = stubFetch(async () => jsonResponse(session));

    await expect(getSession()).resolves.toEqual(session);

    expect(calls[0]?.url).toBe("/api/v1/session");
    expect(calls[0]?.init?.method).toBe("GET");
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("rejects a session body without the boolean roles", async () => {
    stubFetch(async () => jsonResponse({ host: "yes", guest: false, name: "" }));

    const err = await apiError(getSession);

    expect(err.code).toBe("bad_response");
  });
});

describe("getInvite", () => {
  it("encodes the invite into the path and reports a returning guest", async () => {
    const invite: InviteResponse = { joined: true, name: "Ada" };
    const calls = stubFetch(async () => jsonResponse(invite));

    await expect(getInvite("a b")).resolves.toEqual(invite);

    expect(calls[0]?.url).toBe("/api/v1/invites/a%20b");
    expect(calls[0]?.init?.method).toBe("GET");
  });

  it("keeps an invalid invite a stable refusal", async () => {
    stubFetch(async () => jsonResponse({ code: "invalid_invite", message: "That invite link is not valid." }, 404));

    const err = await apiError(() => getInvite("gone"));

    expect(err.status).toBe(404);
    expect(err.code).toBe("invalid_invite");
  });
});

describe("joinParty", () => {
  it("posts only the name and returns the role snapshot", async () => {
    const session: SessionResponse = { host: false, guest: true, name: "Ada" };
    const calls = stubFetch(async () => jsonResponse(session));

    await expect(joinParty("invite1", "Ada")).resolves.toEqual(session);

    expect(calls[0]?.url).toBe("/api/v1/invites/invite1/join");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ name: "Ada" }));
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("keeps a taken name as the server's typed refusal", async () => {
    stubFetch(async () =>
      jsonResponse({ code: "name_taken", message: "That name is taken in this party. Pick another." }, 409),
    );

    const err = await apiError(() => joinParty("invite1", "Ada"));

    expect(err.status).toBe(409);
    expect(err.code).toBe("name_taken");
  });
});

describe("hostLogin", () => {
  it("posts the secret in the body and returns the host role", async () => {
    const session: SessionResponse = { host: true, guest: false, name: "" };
    const calls = stubFetch(async () => jsonResponse(session));

    await expect(hostLogin("s3cret")).resolves.toEqual(session);

    expect(calls[0]?.url).toBe("/api/v1/host/login");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ secret: "s3cret" }));
    expect(calls[0]?.url).not.toContain("s3cret");
  });

  it("keeps a wrong secret and a rate limit apart", async () => {
    stubFetch(async () => jsonResponse({ code: "bad_secret", message: "Wrong secret." }, 401));
    expect((await apiError(() => hostLogin("nope"))).code).toBe("bad_secret");

    stubFetch(async () => jsonResponse({ code: "rate_limited", message: "Too many attempts." }, 429));
    const err = await apiError(() => hostLogin("s3cret"));
    expect(err.status).toBe(429);
    expect(err.code).toBe("rate_limited");
  });
});

describe("describeEntryError", () => {
  it("maps the stable codes to one sentence", () => {
    expect(describeEntryError(new ApiError(0, "network", "fetch failed"))).toBe(
      "Could not reach the party server.",
    );
    expect(describeEntryError(new ApiError(429, "rate_limited", "Too many attempts."))).toBe(
      "Too many attempts. Wait a minute and try again.",
    );
    expect(describeEntryError(new ApiError(404, "invalid_invite", "gone"))).toBe(
      "That invite link is not valid. Ask your host for a fresh QR.",
    );
    expect(describeEntryError(new ApiError(409, "name_taken", "That name is taken in this party."))).toBe(
      "That name is taken in this party.",
    );
    expect(describeEntryError("boom")).toBe("Something went wrong. Try again.");
  });
});

const timedLyrics: NowLyrics = {
  status: "timed",
  lines: [{ start: 8, text: "first timed line" }],
  plain: [],
  cursor: 0,
  credit: "lrclib",
  can_edit: true,
};

const queueRow: QueueEntry = {
  entry_id: "41",
  guest: "Ada",
  title: "Dancing Queen",
  artist: "ABBA",
  cover_url: "",
  state: "waiting",
  boosted: false,
  mine: true,
  can_boost: true,
  can_remove: false,
  lyrics: "missing",
  can_paste: true,
};

const room: RoomState = {
  revision: "12",
  name: "Ada",
  state: "running",
  boost_spent: false,
  now: {
    play_id: "3",
    entry_id: "40",
    title: "Bohemian Rhapsody",
    artist: "Queen",
    album: "A Night at the Opera",
    cover_url: "",
    requester: "Bob",
    duration_ms: 355000,
    playing: true,
    position: 12.5,
    lyrics: timedLyrics,
  },
  queue: [queueRow],
  missing_lyrics: ["41"],
};

describe("getRoomState", () => {
  it("reads the snapshot on the versioned path with cookie credentials", async () => {
    const calls = stubFetch(async () => jsonResponse(room));

    await expect(getRoomState()).resolves.toEqual(room);

    expect(calls[0]?.url).toBe("/api/v1/room/state");
    expect(calls[0]?.init?.method).toBe("GET");
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("accepts a null now as no song and drops the key", async () => {
    stubFetch(async () => jsonResponse({ ...room, now: null, queue: [], missing_lyrics: [] }));

    const state = await getRoomState();

    expect(state.now).toBeUndefined();
    expect(state.queue).toEqual([]);
    expect(state.missing_lyrics).toEqual([]);
  });

  it("rejects ids and revisions that are not decimal strings", async () => {
    stubFetch(async () => jsonResponse({ ...room, revision: 12 }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, queue: [{ ...queueRow, entry_id: 41 }] }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");
  });

  it("rejects an unknown state, a malformed row and bad capabilities", async () => {
    stubFetch(async () => jsonResponse({ ...room, state: "dancing" }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, queue: [{ ...queueRow, state: "finished" }] }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, queue: [{ ...queueRow, can_boost: "yes" }] }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, queue: { 0: queueRow } }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, missing_lyrics: null }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, now: { ...room.now, play_id: 3 } }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, queue: [{ ...queueRow, lyrics: "sung" }] }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...room, now: { ...room.now, lyrics: undefined } }));
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () =>
      jsonResponse({ ...room, now: { ...room.now, lyrics: { ...timedLyrics, plain: [7] } } }),
    );
    expect((await apiError(getRoomState)).code).toBe("bad_response");

    stubFetch(async () =>
      jsonResponse({ ...room, now: { ...room.now, lyrics: { ...timedLyrics, lines: [{ start: "8", text: "x" }] } } }),
    );
    expect((await apiError(getRoomState)).code).toBe("bad_response");
  });

  it("keeps an ended room a 401 the view can tell apart", async () => {
    stubFetch(async () =>
      jsonResponse({ code: "unauthenticated", message: "Open your party invite link to join the queue." }, 401),
    );

    const err = await apiError(getRoomState);

    expect(err.status).toBe(401);
    expect(err.code).toBe("unauthenticated");
  });
});

describe("boostRequest", () => {
  it("posts to the encoded entry and returns the refreshed snapshot", async () => {
    const calls = stubFetch(async () => jsonResponse(room));

    await expect(boostRequest("41")).resolves.toEqual(room);

    expect(calls[0]?.url).toBe("/api/v1/room/requests/41/boost");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("keeps an ownership denial and a spent boost apart", async () => {
    stubFetch(async () => jsonResponse({ code: "not_your_entry", message: "You can only boost your own song." }, 403));
    const denied = await apiError(() => boostRequest("41"));
    expect(denied.status).toBe(403);
    expect(denied.code).toBe("not_your_entry");

    stubFetch(async () => jsonResponse({ code: "boost_spent", message: "You already used your boost this party." }, 409));
    expect((await apiError(() => boostRequest("41"))).code).toBe("boost_spent");
  });
});

describe("host console clients", () => {
  const hostNow = {
    play_id: "3",
    entry_id: "40",
    title: "Bohemian Rhapsody",
    artist: "Queen",
    album: "A Night at the Opera",
    cover_url: "",
    requester: "Ada",
    duration_ms: 355000,
    playing: true,
    position: 12.5,
    lyrics: timedLyrics,
  };
  const hostRow: QueueEntry = {
    entry_id: "51",
    guest: "Ada",
    title: "Dancing Queen",
    artist: "ABBA",
    cover_url: "",
    state: "waiting",
    boosted: false,
    mine: false,
    can_boost: false,
    can_remove: true,
    lyrics: "plain",
    can_paste: true,
  };
  const inactive: HostState = {
    revision: "7",
    active: false,
    state: "",
    invite_url: "",
    invite_qr: "",
    output: "fake player (development)",
    output_id: "",
    output_ready: true,
    queue: [],
  };
  const active: HostState = {
    revision: "9",
    active: true,
    state: "running",
    invite_url: "http://localhost:8080/join/invite1",
    invite_qr: "data:image/png;base64,AAAA",
    output: "Kitchen",
    output_id: "p2",
    output_ready: true,
    now: hostNow,
    queue: [hostRow],
  };

  it("reads both the no-party and the live console", async () => {
    const calls = stubFetch(async () => jsonResponse(inactive));
    const off = await getHostState();
    expect(off).toEqual(inactive);
    expect(off.now).toBeUndefined();
    expect(calls[0]?.url).toBe("/api/v1/host/state");
    expect(calls[0]?.init?.credentials).toBe("same-origin");

    stubFetch(async () => jsonResponse(active));
    expect(await getHostState()).toEqual(active);
  });

  it("rejects a state that contradicts itself or hides a malformed row", async () => {
    stubFetch(async () => jsonResponse({ ...inactive, state: "running" }));
    expect((await apiError(getHostState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...active, state: "dancing" }));
    expect((await apiError(getHostState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...active, queue: [{ ...hostRow, can_remove: "yes" }] }));
    expect((await apiError(getHostState)).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...active, now: { ...hostNow, play_id: 3 } }));
    expect((await apiError(getHostState)).code).toBe("bad_response");
  });

  it("lists players separately and narrows each choice", async () => {
    const choices: OutputsResponse = {
      current_id: "p1",
      outputs: [
        { id: "p1", label: "Web · p1", selected: true },
        { id: "p2", label: "Web · p2", selected: false },
      ],
    };
    const calls = stubFetch(async () => jsonResponse(choices));
    expect(await getHostOutputs()).toEqual(choices);
    expect(calls[0]?.url).toBe("/api/v1/host/outputs");

    stubFetch(async () => jsonResponse({ ...choices, outputs: [{ id: "p1" }] }));
    expect((await apiError(getHostOutputs)).code).toBe("bad_response");
  });

  it("sends each console action on its typed path", async () => {
    const calls = stubFetch(async () => jsonResponse(active));
    await selectHostOutput("p2");
    await startHostParty();
    await playHost();
    await pauseHost();
    await endHostParty();
    await removeHostEntry("51");

    expect(calls.map((call) => `${call.init?.method} ${call.url}`)).toEqual([
      "POST /api/v1/host/output",
      "POST /api/v1/host/party",
      "POST /api/v1/host/play",
      "POST /api/v1/host/pause",
      "POST /api/v1/host/end",
      "DELETE /api/v1/host/requests/51",
    ]);
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ output_id: "p2" }));
    expect(calls[1]?.init?.body).toBeUndefined();
  });

  it("sends exactly the attempt Skip showed", async () => {
    const calls = stubFetch(async () => jsonResponse(active));
    await expect(skipHost("3")).resolves.toEqual(active);
    expect(calls[0]?.url).toBe("/api/v1/host/skip");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ play_id: "3" }));
  });

  it("refuses a missing or malformed attempt without a request", async () => {
    for (const bad of ["", "0", "nope", "3.5"]) {
      const calls = stubFetch(async () => jsonResponse(active));
      const err = await apiError(() => skipHost(bad));
      expect(err.code).toBe("stale_attempt");
      expect(err.status).toBe(0);
      expect(calls).toHaveLength(0);
    }
  });

  it("keeps a stale Skip and an ended party as distinct refusals", async () => {
    stubFetch(async () => jsonResponse({ code: "stale_attempt", message: "That song already changed." }, 409));
    const stale = await apiError(() => skipHost("3"));
    expect(stale.status).toBe(409);
    expect(stale.code).toBe("stale_attempt");

    stubFetch(async () => jsonResponse({ code: "unauthenticated", message: "Sign in as the host." }, 401));
    const expired = await apiError(endHostParty);
    expect(expired.status).toBe(401);
    expect(expired.code).toBe("unauthenticated");
  });
});

describe("lyric clients", () => {
  it("names the entry the paste is for and accepts an empty 204", async () => {
    const calls = stubFetch(async () => new Response(null, { status: 204 }));

    await expect(pasteLyrics("41", "one\ntwo")).resolves.toBeUndefined();

    expect(calls[0]?.url).toBe("/api/v1/lyrics/paste");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ entry_id: "41", text: "one\ntwo" }));
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("refuses a malformed entry locally instead of pasting into whatever plays", async () => {
    for (const bad of ["", "0", "4.1", "nope"]) {
      const calls = stubFetch(async () => new Response(null, { status: 204 }));
      const err = await apiError(() => pasteLyrics(bad, "text"));
      expect(err.status).toBe(0);
      expect(err.code).toBe("entry_gone");
      expect(calls).toHaveLength(0);
    }
  });

  it("keeps an ownership denial, a moved-on song and invalid text apart", async () => {
    stubFetch(async () => jsonResponse({ code: "not_your_entry", message: "Only the requester or the host." }, 403));
    const denied = await apiError(() => pasteLyrics("41", "text"));
    expect(denied.status).toBe(403);
    expect(denied.code).toBe("not_your_entry");

    stubFetch(async () => jsonResponse({ code: "entry_gone", message: "That song already moved on." }, 409));
    const gone = await apiError(() => pasteLyrics("41", "text"));
    expect(gone.status).toBe(409);
    expect(gone.code).toBe("entry_gone");

    stubFetch(async () => jsonResponse({ code: "invalid_lyrics", message: "Up to 500 lines." }, 400));
    expect((await apiError(() => pasteLyrics("41", ""))).code).toBe("invalid_lyrics");
  });

  it("never retries an ambiguous paste failure as a second write", async () => {
    const calls = stubFetch(async () => {
      throw new TypeError("connection reset");
    });

    const err = await apiError(() => pasteLyrics("41", "one\ntwo"));

    expect(err.status).toBe(0);
    expect(err.code).toBe("network");
    expect(calls).toHaveLength(1);
  });

  it("steps the line of exactly the attempt shown", async () => {
    const calls = stubFetch(async () => new Response(null, { status: 204 }));

    await expect(stepLyricLine("3", -1)).resolves.toBeUndefined();

    expect(calls[0]?.url).toBe("/api/v1/lyrics/line");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ play_id: "3", direction: -1 }));
  });

  it("refuses a missing attempt and keeps a stale one a conflict", async () => {
    const calls = stubFetch(async () => new Response(null, { status: 204 }));
    const local = await apiError(() => stepLyricLine("0", 1));
    expect(local.code).toBe("stale_attempt");
    expect(calls).toHaveLength(0);

    stubFetch(async () => jsonResponse({ code: "stale_attempt", message: "That song already changed." }, 409));
    const stale = await apiError(() => stepLyricLine("3", 1));
    expect(stale.status).toBe(409);
    expect(stale.code).toBe("stale_attempt");

    stubFetch(async () => jsonResponse({ code: "not_manual", message: "No manual lines." }, 409));
    expect((await apiError(() => stepLyricLine("3", 1))).code).toBe("not_manual");
  });
});


const stageSnapshot: StageState = {
  revision: "9007199254740993",
  play_id: "3",
  state: "running",
  playing: true,
  position: 42.5,
  sampled_at: 1700000000000,
  output: "fake player (development)",
  qr: "data:image/png;base64,abc",
  qr_x: 40,
  qr_y: 50,
  qr_size: 180,
  track: { title: "Song", artist: "Artist", requester: "Ada", duration_ms: 180000, cover_url: "" },
  lyrics_revision: "7",
  lyrics: { status: "timed", lines: [{ start: 1, end: 2, text: "one" }] },
  manual: false,
  cursor: 0,
  cursor_revision: "2",
  queue: [
    { name: "Ada", title: "Song", artist: "Artist", cover_url: "", boosted: false, current: true, position: 0 },
  ],
};

describe("getStageState", () => {
  it("asks for one poll and names the attempt and lyric revision on screen", async () => {
    const calls = stubFetch(async () => jsonResponse(stageSnapshot));

    const state = await getStageState("7", "9007199254740993");

    expect(calls[0]?.url).toBe("/api/v1/stage/state?since=7&play=9007199254740993");
    expect(calls[0]?.init?.method).toBe("GET");
    expect(calls[0]?.init?.credentials).toBe("same-origin");
    expect(state).toEqual(stageSnapshot);
    // The attempt id survives past the safe integer range: no rounding.
    expect(state.play_id).toBe("3");
    expect(state.revision).toBe("9007199254740993");
  });

  it("passes the cancellation signal through a read on unmount", async () => {
    const calls = stubFetch(async () => jsonResponse(stageSnapshot));
    const controller = new AbortController();

    await getStageState("-1", "0", controller.signal);

    expect(calls[0]?.init?.signal).toBe(controller.signal);
  });

  it("accepts a null track and idle as the idle screen and drops the keys", async () => {
    stubFetch(async () => jsonResponse({ ...stageSnapshot, track: null, lyrics: null, idle: { join_url: "http://x/join/abc", qr: "data:image/png;base64,q" } }));

    const state = await getStageState("-1", "0");

    expect(state.track).toBeUndefined();
    expect(state.lyrics).toBeUndefined();
    expect(state.idle?.join_url).toBe("http://x/join/abc");
  });

  it("rejects revisions and attempt ids that are not decimal strings", async () => {
    stubFetch(async () => jsonResponse({ ...stageSnapshot, revision: 12 }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...stageSnapshot, play_id: 3 }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...stageSnapshot, lyrics_revision: "1.5" }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");
  });

  it("rejects malformed lyric lines and an unknown QR geometry", async () => {
    stubFetch(async () => jsonResponse({ ...stageSnapshot, lyrics: { status: "timed", lines: [{ start: "1", text: "one" }] } }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...stageSnapshot, qr_size: "big" }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");

    stubFetch(async () => jsonResponse({ ...stageSnapshot, queue: [{ ...stageSnapshot.queue[0], current: "yes" }] }));
    expect((await apiError(() => getStageState("-1", "0"))).code).toBe("bad_response");
  });

  it("surfaces an expired host session as the status the stage clears on", async () => {
    stubFetch(async () => jsonResponse({ code: "unauthenticated", message: "Sign in as the host to use the console." }, 401));

    const err = await apiError(() => getStageState("-1", "0"));

    expect(err.status).toBe(401);
    expect(err.code).toBe("unauthenticated");
  });
});

describe("saveStageQR", () => {
  it("posts the placement as JSON and accepts an empty 204", async () => {
    const calls = stubFetch(async () => new Response(null, { status: 204 }));

    await expect(saveStageQR({ x: 40, y: 50, size: 180 })).resolves.toBeUndefined();

    expect(calls[0]?.url).toBe("/api/v1/stage/qr");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(calls[0]?.init?.body).toBe(JSON.stringify({ x: 40, y: 50, size: 180 }));
    expect(calls[0]?.init?.credentials).toBe("same-origin");
  });

  it("keeps a refused placement a typed error instead of a network failure", async () => {
    stubFetch(async () => jsonResponse({ code: "bad_geometry", message: "That place on the stage does not fit the QR." }, 400));

    const err = await apiError(() => saveStageQR({ x: -1, y: 10, size: 150 }));

    expect(err.status).toBe(400);
    expect(err.code).toBe("bad_geometry");
  });
});

describe("isAbortError", () => {
  it("recognises only the cancellation code", () => {
    expect(isAbortError(new ApiError(0, "aborted", "cancelled"))).toBe(true);
    expect(isAbortError(new ApiError(0, "network", "down"))).toBe(false);
    expect(isAbortError(new Error("boom"))).toBe(false);
  });
});
