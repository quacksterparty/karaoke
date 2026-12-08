// Regressions from the Svelte migration review, in the fake-backed binary:
// paste drafts, the host's Next line after the last song, a mixed-role host
// expiry, stage furniture on a same-attempt queue change, the QR keyboard
// nudge, and search cancellation (including a still-pending debounce).
//
// Replies are held or fulfilled explicitly; nothing waits for an arbitrary
// delay. The fake catalog and the isolated fake party server are the only
// backends.

import type { BrowserContext, Page, Request, Response, Route } from "@playwright/test";
import { expect, test } from "@playwright/test";
import type { SearchResponse, SearchResult } from "../src/lib/api-types";

const HOST_SECRET = "browser-test";
// The Go session cookies, so a mixed-role test can drop one and keep the other.
const HOST_COOKIE = "qk_host";
const REDUCED_MOTION = { reducedMotion: "reduce" } as const;

// The host login is rate limited, so the suite signs in once and copies the
// cookie into each test's context. Guests keep their own isolated contexts.
let hostCookies: Awaited<ReturnType<BrowserContext["cookies"]>> = [];

test.beforeAll(async ({ browser }, testInfo) => {
  const baseURL = testInfo.project.use.baseURL;
  if (baseURL === undefined) {
    throw new Error("The Playwright config must set baseURL.");
  }
  const context = await browser.newContext({ baseURL, ...REDUCED_MOTION });
  try {
    const page = await context.newPage();
    await page.goto("/host");
    await page.getByLabel("Host secret").fill(HOST_SECRET);
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByRole("button", { name: "Start a party" })).toBeVisible();
    hostCookies = await context.cookies();
  } finally {
    await context.close();
  }
});

// The fake server holds one party: leave no party behind for the next file.
test.afterEach(async ({ page }, testInfo) => {
  const baseURL = testInfo.project.use.baseURL;
  if (baseURL === undefined) {
    return;
  }
  await page.request.post("/api/v1/host/end", { headers: { Origin: baseURL } });
});

function defer<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

/** One browser frame after a response so a held read has reached the view. */
async function settle(page: Page): Promise<void> {
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => done())));
}

function isPasteWrite(response: Response): boolean {
  return response.url().endsWith("/api/v1/lyrics/paste") && response.request().method() === "POST";
}

function inviterFrom(state: unknown): string {
  if (
    typeof state !== "object" ||
    state === null ||
    !("invite_url" in state) ||
    typeof state.invite_url !== "string" ||
    state.invite_url === ""
  ) {
    throw new Error("the started party has no invite");
  }
  return state.invite_url;
}

/** Start from the host API so every test begins with an empty queue. */
async function startEmptyParty(host: Page): Promise<string> {
  await host.context().addCookies(hostCookies);
  await host.goto("/host");
  const origin = new URL(host.url()).origin;
  const headers = { Origin: origin };
  // Ending nothing is a 409; either way this test owns the party from here.
  await host.request.post("/api/v1/host/end", { headers });
  const started = await host.request.post("/api/v1/host/party", { headers });
  if (!started.ok()) {
    throw new Error(`start party: ${started.status()} ${await started.text()}`);
  }
  const invite = inviterFrom(await started.json());
  await host.reload();
  await expect(host.getByRole("button", { name: "End party" })).toBeVisible();
  return invite;
}

async function joinGuest(page: Page, invite: string, name: string): Promise<void> {
  await page.goto(invite);
  await page.getByLabel("Your name").fill(name);
  await page.getByRole("button", { name: "Join the queue" }).click();
  await expect(page).toHaveURL(/\/room$/);
}

async function addSong(page: Page, title: string): Promise<void> {
  await page.getByRole("searchbox", { name: "Find a song" }).fill(title);
  await page.getByRole("button", { name: `Add ${title} to the queue`, exact: true }).click();
}

/** Hold one matching write until release(), then let it through. */
async function holdWrite(page: Page, pattern: string) {
  const started = defer<void>();
  const gate = defer<void>();
  const finished = defer<void>();
  await page.route(pattern, async (route) => {
    started.resolve();
    await gate.promise;
    try {
      await route.continue();
    } catch {
      // The page cancelled the write before it was released.
    }
    finished.resolve();
  });
  return {
    started: started.promise,
    finished: finished.promise,
    release: () => gate.resolve(),
  };
}

const dancing: SearchResult = {
  provider: "fake",
  track_id: "f1",
  title: "Dancing Queen",
  artist: "ABBA",
  album: "Arrival",
  duration_ms: 231_000,
  cover_url: "",
};

const bohemian: SearchResult = {
  provider: "fake",
  track_id: "f2",
  title: "Bohemian Rhapsody",
  artist: "Queen",
  album: "A Night at the Opera",
  duration_ms: 355_000,
  cover_url: "",
};

const stale: SearchResult = { ...dancing, track_id: "f3", title: "Stale Dan" };

function searchPage(query: string, results: SearchResult[]): SearchResponse {
  return { query, results, next_show: 0 };
}

function fulfillSearch(route: Route, page: SearchResponse): Promise<void> {
  return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(page) });
}

function record(value: unknown): Record<string, unknown> | null {
  return typeof value === "object" && value !== null ? (value as Record<string, unknown>) : null;
}

/** Make the fake song look lyric-less to the guest, so paste is offered. */
function withMissingLyrics(body: unknown): unknown {
  const state = record(body);
  if (state === null) {
    return body;
  }
  const playback = record(state.now);
  const lyrics = playback === null ? null : record(playback.lyrics);
  if (playback !== null && lyrics !== null) {
    playback.lyrics = { ...lyrics, status: "not_found", lines: [], plain: [], cursor: 0 };
  }
  const queue = state.queue;
  if (Array.isArray(queue)) {
    for (const row of queue) {
      const entry = record(row);
      if (entry !== null && entry.can_paste === true) {
        entry.lyrics = "missing";
      }
    }
  }
  return state;
}

async function offerPaste(page: Page): Promise<void> {
  await page.route("**/api/v1/room/state", async (route) => {
    const response = await route.fetch();
    await route.fulfill({
      status: response.status(),
      contentType: "application/json",
      body: JSON.stringify(withMissingLyrics(await response.json())),
    });
  });
}

test("a held paste reply cannot close or clear a reopened dialog", async ({ page: host, browser }) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await offerPaste(guest);
    await joinGuest(guest, invite, "Ada Paste");
    await addSong(guest, "Dancing Queen");

    const open = guest.getByRole("button", { name: "Paste lyrics for Dancing Queen" });
    await open.click();
    const dialog = guest.getByRole("dialog");
    const draft = dialog.locator("textarea");
    const save = dialog.getByRole("button", { name: "Use these lines" });
    await expect(dialog).toBeVisible();
    await draft.fill("hold this draft");

    // 1) Escape follows the disabled Cancel policy: the draft and dialog stay.
    const escapeWrite = await holdWrite(guest, "**/api/v1/lyrics/paste");
    await save.click();
    await escapeWrite.started;
    await guest.keyboard.press("Escape");
    await expect(dialog).toBeVisible();
    await expect(draft).toHaveValue("hold this draft");

    const answeredOnce = guest.waitForResponse(isPasteWrite);
    await escapeWrite.release();
    await answeredOnce;
    await expect(dialog).toBeHidden();
    await guest.unroute("**/api/v1/lyrics/paste");

    // 2) A late accepted write cannot clear a reopened draft.
    await open.click();
    await expect(dialog).toBeVisible();
    await expect(draft).toHaveValue("");
    await draft.fill("first draft");
    const lateWrite = await holdWrite(guest, "**/api/v1/lyrics/paste");
    await save.click();
    await lateWrite.started;
    // Close the native dialog while that write is pending, as a browser-level
    // dismissal can, then reopen the same song and type a new draft.
    await guest.evaluate(() => {
      const element = document.querySelector("dialog[aria-labelledby='paste-title']");
      if (element instanceof HTMLDialogElement) element.close();
    });
    await expect(dialog).toBeHidden();
    await settle(guest); // the close event belongs to the dismissed dialog
    await open.click();
    await expect(dialog).toBeVisible();
    await draft.fill("second draft");

    const answeredAgain = guest.waitForResponse(isPasteWrite);
    await lateWrite.release();
    await answeredAgain;
    await settle(guest);
    await expect(dialog).toBeVisible();
    await expect(draft).toHaveValue("second draft");
  } finally {
    await guest.close();
  }
});

test("a refused paste keeps the draft, its focus, and sends one write", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  let writes = 0;
  try {
    await offerPaste(guest);
    await guest.route("**/api/v1/lyrics/paste", async (route) => {
      writes += 1;
      await route.fulfill({
        status: 400,
        contentType: "application/json",
        body: JSON.stringify({ code: "invalid_lyrics", message: "Paste lyrics of up to 500 lines and 32 KiB." }),
      });
    });
    await joinGuest(guest, invite, "Ada Refused");
    await addSong(guest, "Dancing Queen");

    await guest.getByRole("button", { name: "Paste lyrics for Dancing Queen" }).click();
    const dialog = guest.getByRole("dialog");
    const draft = dialog.locator("textarea");
    await draft.fill("keep my draft");
    await dialog.getByRole("button", { name: "Use these lines" }).click();

    await expect(dialog.getByRole("alert")).toHaveText("Paste lyrics of up to 500 lines and 32 KiB.");
    await expect(draft).toHaveValue("keep my draft");
    await expect(draft).toBeFocused();
    expect(writes).toBe(1);

    // Once the write settled, Escape closes again.
    await guest.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  } finally {
    await guest.close();
  }
});

test("a pending Next line after the last song does not sign the host out", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await joinGuest(guest, invite, "Ada Line");
    await addSong(guest, "Wonderwall");
    const row = host.getByRole("listitem").filter({ has: host.getByText("Wonderwall", { exact: true }) });
    await expect(row).toBeVisible();
    await host.getByRole("button", { name: "Play / Resume" }).click();
    await expect(host.getByRole("button", { name: "Next line" })).toBeVisible();

    const write = await holdWrite(host, "**/api/v1/lyrics/line");
    await host.getByRole("button", { name: "Next line" }).click();
    await write.started;
    await host.getByRole("button", { name: "Skip" }).click();
    await expect(host.getByRole("status").filter({ hasText: "Skipped." })).toBeVisible();
    await expect(host.getByText("Queue is empty.")).toBeVisible();

    const answered = host.waitForResponse(
      (response) => response.url().endsWith("/api/v1/lyrics/line") && response.request().method() === "POST",
    );
    await write.release();
    await write.finished;
    const response = await answered;
    expect(response.status()).toBe(409);
    expect(record(await response.json())?.code).toBe("stale_attempt");
    await settle(host);

    // A stale attempt is a resync, not a lost host session.
    await expect(host.getByText("Host sign-in needed")).toHaveCount(0);
    await expect(host.getByText("Queue is empty.")).toBeVisible();
  } finally {
    await guest.close();
  }
});

test("a mixed-role browser that loses only its host role clears the console", async ({
  page: host,
}) => {
  try {
    const invite = await startEmptyParty(host);
    // The same browser also claims a guest place: both session cookies exist.
    await joinGuest(host, invite, "Mixed Host");
    await host.goto("/host");
    await expect(host.getByRole("link", { name: /\/join\// })).toBeVisible();

    // Drop only the host cookie; the guest session stays.
    await host.context().clearCookies({ name: HOST_COOKIE });
    const session = record(await (await host.request.get("/api/v1/session")).json());
    expect(session?.host).toBe(false);
    expect(session?.guest).toBe(true);
    const state = await host.request.get("/api/v1/host/state");
    expect(state.status()).toBe(403);
    expect(record(await state.json())?.code).toBe("forbidden");

    // Coming back to the foreground is enough to notice the lost role.
    await host.bringToFront();
    await host.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
    await expect(host.getByRole("heading", { name: "Host sign-in needed" })).toBeVisible();
    await expect(host.getByRole("link", { name: /\/join\// })).toHaveCount(0);
  } finally {
    // afterEach needs the host session to end this test's party.
    await host.context().addCookies(hostCookies);
  }
});

test("the playing stage keeps its Next footer, lyric DOM and saved QR", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await joinGuest(guest, invite, "Ada Stage");
    await addSong(guest, "Dancing Queen");
    await guest.getByRole("status").filter({ hasText: "Added Dancing Queen to the queue." }).waitFor();
    await host.getByRole("button", { name: "Play / Resume" }).click();
    await host.goto("/stage");

    // A same-attempt queue change reaches the Next footer without rebuilding
    // the lyric track.
    const title = host.locator(".meta-title");
    await expect(title).toHaveText("Dancing Queen");
    const lyric = host.locator(".lyric-line").first();
    await expect(lyric).toBeVisible();
    await expect(host.locator(".next-row")).toHaveCount(0);
    await lyric.evaluate((element) => element.setAttribute("data-probe", "same"));
    await addSong(guest, "Bohemian Rhapsody");
    await expect(host.locator(".next-row")).toContainText("Bohemian Rhapsody");
    await expect(title).toHaveText("Dancing Queen");
    await expect(lyric).toHaveAttribute("data-probe", "same");

    // The invite nudge writes its own geometry and survives a reload.
    const qr = host.getByRole("button", { name: /Invite QR code\./ });
    await expect(qr).toBeVisible();
    await expect(qr).toHaveCSS("left", "24px");
    const posted = host.waitForRequest(
      (request: Request) => request.url().endsWith("/api/v1/stage/qr") && request.method() === "POST",
    );
    await qr.focus();
    await qr.press("ArrowRight");
    await expect(qr).toHaveCSS("left", "34px");
    const body: unknown = (await posted).postDataJSON();
    expect(body).toEqual({ x: 34, y: 24, size: 132 });

    await host.reload();
    await expect(qr).toBeVisible();
    await expect(qr).toHaveCSS("left", "34px");
  } finally {
    await guest.close();
  }
});

test("an outside click cancels a search that is scheduled or held", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  let searches = 0;
  try {
    await joinGuest(guest, invite, "Ada Dismiss");
    await guest.clock.install();
    const held = defer<void>();
    const gate = defer<void>();
    await guest.route("**/api/v1/room/search?**", async (route) => {
      searches += 1;
      held.resolve();
      await gate.promise;
      await fulfillSearch(route, searchPage("bohemian", [bohemian])).catch(() => {});
    });

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    const header = guest.getByRole("heading", { level: 1 });

    // 1) Only the debounce is pending: the outside click cancels it.
    await box.fill("dancing");
    await header.click();
    await guest.clock.fastForward(400);
    await guest.clock.runFor(16);
    await expect(guest.getByText("Searching…")).toBeHidden();
    await expect(guest.getByRole("button", { name: "Add Dancing Queen to the queue" })).toHaveCount(0);
    expect(searches).toBe(0);

    // 2) A read already in flight is aborted, so its answer cannot reopen it.
    await box.fill("bohemian");
    await guest.clock.fastForward(350);
    await held.promise;
    await header.click();
    await expect(guest.getByText("Searching…")).toBeHidden();
    gate.resolve();
    await guest.clock.runFor(16);
    await expect(guest.getByRole("button", { name: "Add Bohemian Rhapsody to the queue" })).toHaveCount(0);
  } finally {
    await guest.close();
  }
});

test("an edited query cannot show the read made during its debounce", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await joinGuest(guest, invite, "Ada Edit");
    await guest.clock.install();

    const firstStarted = defer<void>();
    const secondStarted = defer<void>();
    const releaseFirst = defer<void>();
    const releaseSecond = defer<void>();
    const firstDone = defer<void>();
    let requests = 0;
    await guest.route("**/api/v1/room/search?**", async (route) => {
      requests += 1;
      if (requests === 1) {
        firstStarted.resolve();
        await releaseFirst.promise;
        await fulfillSearch(route, searchPage("dan", [stale])).catch(() => {});
        firstDone.resolve();
        return;
      }
      secondStarted.resolve();
      await releaseSecond.promise;
      await fulfillSearch(route, searchPage("dancing", [dancing])).catch(() => {});
    });

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    await box.fill("dan");
    await guest.clock.fastForward(350);
    await firstStarted.promise;

    // Edit while the first read is still pending: its answer must not land.
    await box.fill("dancing");
    releaseFirst.resolve();
    await firstDone.promise;
    await guest.evaluate(() => 0);
    await guest.clock.fastForward(350);
    await secondStarted.promise;

    await expect(guest.getByRole("button", { name: "Add Stale Dan to the queue" })).toHaveCount(0);
    releaseSecond.resolve();
    await expect(guest.getByRole("button", { name: "Add Dancing Queen to the queue" })).toBeVisible();
  } finally {
    await guest.close();
  }
});

test("a late Add leaves a newer search on screen", async ({ page: host, browser }) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await guest.route("**/api/v1/room/search?**", async (route) => {
      const query = new URL(route.request().url()).searchParams.get("q") ?? "";
      const results = query.toLowerCase().includes("bohemian") ? [bohemian] : [dancing];
      await fulfillSearch(route, searchPage(query, results));
    });
    await joinGuest(guest, invite, "Ada Add");

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    await box.fill("dancing");
    const addDancing = guest.getByRole("button", { name: "Add Dancing Queen to the queue" });
    await expect(addDancing).toBeVisible();

    const write = await holdWrite(guest, "**/api/v1/room/requests");
    await addDancing.click();
    await write.started;

    // A newer search finishes while the Add is still in flight.
    await box.fill("bohemian");
    const addBohemian = guest.getByRole("button", { name: "Add Bohemian Rhapsody to the queue" });
    await expect(addBohemian).toBeVisible();

    await write.release();
    await expect(
      guest.getByRole("status").filter({ hasText: "Added Dancing Queen to the queue." }),
    ).toBeVisible();

    // The late Add keeps the newer query and its results.
    await expect(box).toHaveValue("bohemian");
    await expect(addBohemian).toBeVisible();
  } finally {
    await guest.close();
  }
});
