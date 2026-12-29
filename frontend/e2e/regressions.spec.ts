// Regressions from the Svelte migration review, in the fake-backed binary:
// paste drafts, the host's Next line after the last song, a mixed-role host
// expiry, stage furniture on a same-attempt queue change, the QR keyboard
// nudge, and search cancellation (including a still-pending debounce).
//
// Replies are held or fulfilled explicitly; nothing waits for an arbitrary
// delay. The fake catalog and the isolated fake party server are the only
// backends.

import type {
  BrowserContext,
  Page,
  Request,
  Response,
  Route,
} from "@playwright/test";
import { expect, test } from "@playwright/test";
import type {
  SearchResponse,
  SearchResult,
  StageState,
} from "../src/lib/api-types";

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
    await expect(
      page.getByRole("button", { name: "Start a party" }),
    ).toBeVisible();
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
  await page.evaluate(
    () => new Promise<void>((done) => requestAnimationFrame(() => done())),
  );
}

function isPasteWrite(response: Response): boolean {
  return (
    response.url().endsWith("/api/v1/lyrics/paste") &&
    response.request().method() === "POST"
  );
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

async function joinGuest(
  page: Page,
  invite: string,
  name: string,
): Promise<void> {
  await page.goto(invite);
  await page.getByLabel("Your name").fill(name);
  await page.getByRole("button", { name: "Join the queue" }).click();
  await expect(page).toHaveURL(/\/room$/);
}

async function addSong(page: Page, title: string): Promise<void> {
  await page.getByRole("searchbox", { name: "Find a song" }).fill(title);
  await page
    .getByRole("button", { name: `Add ${title} to the queue`, exact: true })
    .click();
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
  return route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(page),
  });
}

function record(value: unknown): Record<string, unknown> | null {
  return typeof value === "object" && value !== null
    ? (value as Record<string, unknown>)
    : null;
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
    playback.lyrics = {
      ...lyrics,
      status: "not_found",
      lines: [],
      plain: [],
      cursor: 0,
    };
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

test("entry forms restore focus after refusal and returning guests skip sign-up", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await guest.route("**/api/v1/host/login", (route) =>
      route.fulfill({
        status: 403,
        json: { code: "bad_secret", message: "Secret refused." },
      }),
    );
    await guest.goto(new URL("/host", invite).href);
    const secret = guest.getByLabel("Host secret");
    await expect(secret).toBeFocused();
    await secret.fill("wrong");
    await guest.getByRole("button", { name: "Sign in" }).click();
    await expect(guest.getByRole("alert")).toHaveText("Secret refused.");
    await expect(secret).toBeFocused();

    const joinPath = "**/api/v1/invites/*/join";
    await guest.route(joinPath, (route) =>
      route.fulfill({
        status: 409,
        json: { code: "name_taken", message: "That name is taken." },
      }),
    );
    await guest.goto(invite);
    const name = guest.getByLabel("Your name");
    await expect(name).toBeFocused();
    await name.fill("Ada Entry");
    await guest.getByRole("button", { name: "Join the queue" }).click();
    await expect(guest.getByRole("alert")).toHaveText("That name is taken.");
    await expect(name).toBeFocused();

    await guest.unroute(joinPath);
    await guest.getByRole("button", { name: "Join the queue" }).click();
    await expect(guest).toHaveURL(/\/room$/);
    await guest.goto(invite);
    await expect(guest).toHaveURL(/\/room$/);
  } finally {
    await guest.close();
  }
});

test("a held paste reply cannot close or clear a reopened dialog", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await offerPaste(guest);
    await joinGuest(guest, invite, "Ada Paste");
    await addSong(guest, "Dancing Queen");

    const open = guest.getByRole("button", {
      name: "Paste lyrics for Dancing Queen",
    });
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
      const element = document.querySelector(
        "dialog[aria-labelledby='paste-title']",
      );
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
    await guest.unrouteAll({ behavior: "ignoreErrors" });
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
        body: JSON.stringify({
          code: "invalid_lyrics",
          message: "Paste lyrics of up to 500 lines and 32 KiB.",
        }),
      });
    });
    await joinGuest(guest, invite, "Ada Refused");
    await addSong(guest, "Dancing Queen");

    await guest
      .getByRole("button", { name: "Paste lyrics for Dancing Queen" })
      .click();
    const dialog = guest.getByRole("dialog");
    const draft = dialog.locator("textarea");
    await draft.fill("keep my draft");
    await dialog.getByRole("button", { name: "Use these lines" }).click();

    await expect(dialog.getByRole("alert")).toHaveText(
      "Paste lyrics of up to 500 lines and 32 KiB.",
    );
    await expect(draft).toHaveValue("keep my draft");
    await expect(draft).toBeFocused();
    expect(writes).toBe(1);

    // Once the write settled, Escape closes again.
    await guest.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  } finally {
    await guest.unrouteAll({ behavior: "ignoreErrors" });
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
    const row = host
      .getByRole("listitem")
      .filter({ has: host.getByText("Wonderwall", { exact: true }) });
    await expect(row).toBeVisible();
    await host.getByRole("button", { name: "Play / Resume" }).click();
    await expect(host.getByRole("button", { name: "Next line" })).toBeVisible();

    const write = await holdWrite(host, "**/api/v1/lyrics/line");
    await host.getByRole("button", { name: "Next line" }).click();
    await write.started;
    await host.getByRole("button", { name: "Skip" }).click();
    await expect(
      host.getByRole("status").filter({ hasText: "Skipped." }),
    ).toBeVisible();
    await expect(host.getByText("Queue is empty.")).toBeVisible();

    const answered = host.waitForResponse(
      (response) =>
        response.url().endsWith("/api/v1/lyrics/line") &&
        response.request().method() === "POST",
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
    const session = record(
      await (await host.request.get("/api/v1/session")).json(),
    );
    expect(session?.host).toBe(false);
    expect(session?.guest).toBe(true);
    const state = await host.request.get("/api/v1/host/state");
    expect(state.status()).toBe(403);
    expect(record(await state.json())?.code).toBe("forbidden");

    // Coming back to the foreground is enough to notice the lost role.
    await host.bringToFront();
    await host.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await expect(
      host.getByRole("heading", { name: "Host sign-in needed" }),
    ).toBeVisible();
    await expect(host.getByRole("link", { name: /\/join\// })).toHaveCount(0);
  } finally {
    // afterEach needs the host session to end this test's party.
    await host.context().addCookies(hostCookies);
  }
});

test("the stage streams playback without rebuilding lyrics or losing queue and QR state", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await joinGuest(guest, invite, "Ada Stage");
    await addSong(guest, "Dancing Queen");
    await guest
      .getByRole("status")
      .filter({ hasText: "Added Dancing Queen to the queue." })
      .waitFor();
    await host.getByRole("button", { name: "Play / Resume" }).click();
    await host.addInitScript(() => {
      window.EventSource = class extends EventSource {
        constructor(url: string | URL, options?: EventSourceInit) {
          super(url, options);
          if (!String(url).includes("kind=stage")) return;
          this.addEventListener("playback", () => {
            document.documentElement.dataset.playbackPush = "ready";
          });
          window.addEventListener(
            "drop-stage-stream",
            () => {
              this.close();
              this.dispatchEvent(new Event("error"));
            },
            { once: true },
          );
        }
      };
    });
    let reads = 0;
    const stageRead = "**/api/v1/stage/state?**";
    await host.route(stageRead, (route) => {
      reads++;
      return route.continue();
    });

    await host.clock.install();
    await host.goto("/stage");

    // A same-attempt queue change reaches the Next footer without rebuilding
    // the lyric track.
    const title = host.locator(".meta-title");
    await expect(title).toHaveText("Dancing Queen");
    const lyric = host.locator(".lyric-line").first();
    await expect(lyric).toBeVisible();
    await expect(host.locator(".next-row")).toHaveCount(0);
    await lyric.evaluate((element) =>
      element.setAttribute("data-probe", "same"),
    );
    await addSong(guest, "Bohemian Rhapsody");
    await expect(host.locator(".next-row")).toContainText("Bohemian Rhapsody");
    await expect(title).toHaveText("Dancing Queen");
    await expect(lyric).toHaveAttribute("data-probe", "same");

    // The invite nudge writes its own geometry and survives a reload.
    const qr = host.getByRole("button", { name: /Invite QR code\./ });
    await expect(qr).toBeVisible();
    await expect(qr).toHaveCSS("left", "24px");
    const posted = host.waitForRequest(
      (request: Request) =>
        request.url().endsWith("/api/v1/stage/qr") &&
        request.method() === "POST",
    );
    await qr.focus();
    await qr.press("ArrowRight");
    await expect(qr).toHaveCSS("left", "34px");
    const body: unknown = (await posted).postDataJSON();
    expect(body).toEqual({ x: 34, y: 24, size: 132 });

    await host.reload();
    await expect(qr).toBeVisible();
    await expect(qr).toHaveCSS("left", "34px");

    await expect(host.locator("html")).toHaveAttribute(
      "data-playback-push",
      "ready",
    );
    const initialReads = reads;
    await host.clock.runFor(2500);
    // At most the fast poll queued before the stream proved it carries playback.
    expect(reads - initialReads).toBeLessThanOrEqual(1);

    const refreshed = host.waitForResponse(stageRead);
    await host.evaluate(() =>
      window.dispatchEvent(new Event("drop-stage-stream")),
    );
    expect((await refreshed).ok()).toBe(true);
    const nextPoll = host.waitForResponse(stageRead);
    await host.clock.runFor(550);
    expect((await nextPoll).ok()).toBe(true);
  } finally {
    await guest.close();
  }
});

test("the stage clocks words locally and centers the slot after a seek", async ({
  page,
}) => {
  await page.context().addCookies(hostCookies);
  await page.clock.install();
  let sample: StageState = {
    revision: "1",
    play_id: "1",
    state: "paused",
    playing: false,
    position: 0,
    sampled_at: 0,
    track: {
      title: "Test song",
      artist: "",
      requester: "",
      duration_ms: 60_000,
      cover_url: "",
    },
    lyrics_revision: "1",
    lyrics: {
      status: "synced",
      lines: [
        {
          start: 2,
          end: 4,
          text: "One two",
          words: [
            { start: 2, text: "One" },
            { start: 2.25, text: " two" },
          ],
        },
      ],
    },
    cursor: 0,
    cursor_revision: "0",
    manual: false,
    output: "",
    queue: [],
    qr: "",
    qr_x: -1,
    qr_y: -1,
    qr_size: -1,
  };
  await page.route("**/api/v1/stage/state?**", (route) =>
    route.fulfill({ json: sample }),
  );
  await page.goto("/stage");

  const countdown = page.locator(".ring-slot:not([hidden])");
  const active = page.locator(".lyric-block.active");
  const words = page.locator(".word");
  const time = page.locator(".stage-time");

  await expect(countdown).toContainText("2");
  await expect(countdown.locator(".ring")).toHaveClass(/held/);
  await expect(active).toHaveCount(0);

  sample = { ...sample, state: "running", playing: true, position: 2 };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(active).toHaveText("One two");
  await page.clock.runFor(350);
  await expect(words.nth(1)).toHaveClass(/sung/);

  sample = { ...sample, state: "paused", playing: false, position: 3 };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(time).toHaveText(/0:03 \/ 1:00\s+·\s+Paused/);
  await page.clock.runFor(1100);
  await expect(time).toHaveText(/0:03 \/ 1:00\s+·\s+Paused/);

  sample = { ...sample, position: 0 };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(active).toHaveCount(0);
  await expect(countdown).toBeVisible();
  await expect(words.nth(1)).not.toHaveClass(/sung/);
  await expect
    .poll(async () => {
      const ring = await countdown.boundingBox();
      const viewport = await page.locator(".lyric-viewport").boundingBox();
      if (!ring || !viewport) return Infinity;
      return Math.abs(
        ring.y + ring.height / 2 - viewport.y - viewport.height / 2,
      );
    })
    .toBeLessThan(2);
});

test("the stage slide keeps one target while the active lyric grows", async ({
  page,
}) => {
  await page.context().addCookies(hostCookies);
  await page.setViewportSize({ width: 1280, height: 720 });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  const start = Date.now();
  await page.clock.install({ time: start });
  await page.clock.pauseAt(start + 1_000);

  let sample: StageState = {
    revision: "1",
    play_id: "1",
    state: "paused",
    playing: false,
    position: 0,
    sampled_at: 0,
    track: {
      title: "Test song",
      artist: "",
      requester: "",
      duration_ms: 60_000,
      cover_url: "",
    },
    lyrics_revision: "1",
    lyrics: {
      status: "plain_only",
      plain: "First line\nSecond line\nThird line",
    },
    cursor: 0,
    cursor_revision: "0",
    manual: true,
    output: "",
    queue: [],
    qr: "",
    qr_x: -1,
    qr_y: -1,
    qr_size: -1,
  };
  const stageRead = "**/api/v1/stage/state?**";
  await page.route(stageRead, (route) => route.fulfill({ json: sample }));
  await page.goto("/stage");
  const active = page.locator(".lyric-block.active");
  const track = page.locator(".lyric-track");
  await expect(active).toHaveText("First line");
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  const firstTarget = await track.evaluate(
    (element) => element.style.transform,
  );

  sample = {
    ...sample,
    revision: "2",
    cursor: 1,
    cursor_revision: "1",
    sampled_at: 1,
  };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(active).toHaveText("Second line");
  const slideTarget = await track.evaluate(
    (element) => element.style.transform,
  );
  expect(slideTarget).not.toBe(firstTarget);
  await active.evaluate(async (element) => {
    for (const animation of element.getAnimations()) {
      if (
        animation instanceof CSSTransition &&
        animation.transitionProperty === "font-size"
      ) {
        await animation.finished;
      }
    }
  });

  // Let the next playback poll redraw the clock without advancing the manual lyric.
  sample = { ...sample, position: 3, sampled_at: 2 };
  const polled = page.waitForResponse(stageRead);
  await page.clock.runFor(500);
  expect((await polled).ok()).toBe(true);
  await expect(page.locator(".stage-time")).toHaveText(/0:03 \/ 1:00/);
  expect(await track.evaluate((element) => element.style.transform)).toBe(
    slideTarget,
  );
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
      await fulfillSearch(route, searchPage("bohemian", [bohemian])).catch(
        () => {},
      );
    });

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    const header = guest.getByRole("heading", { level: 1 });

    // 1) Only the debounce is pending: the outside click cancels it.
    await box.fill("dancing");
    await header.click();
    await guest.clock.fastForward(400);
    await guest.clock.runFor(16);
    await expect(guest.getByText("Searching…")).toBeHidden();
    await expect(
      guest.getByRole("button", { name: "Add Dancing Queen to the queue" }),
    ).toHaveCount(0);
    expect(searches).toBe(0);

    // 2) A read already in flight is aborted, so its answer cannot reopen it.
    await box.fill("bohemian");
    await guest.clock.fastForward(350);
    await held.promise;
    await header.click();
    await expect(guest.getByText("Searching…")).toBeHidden();
    gate.resolve();
    await guest.clock.runFor(16);
    await expect(
      guest.getByRole("button", { name: "Add Bohemian Rhapsody to the queue" }),
    ).toHaveCount(0);
  } finally {
    await guest.close();
  }
});

test("editing a query hides old results and cancels an in-flight More", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await joinGuest(guest, invite, "Ada Edit");
    await guest.clock.install();

    const moreStarted = defer<void>();
    const releaseMore = defer<void>();
    const moreDone = defer<void>();
    const nextStarted = defer<void>();
    const releaseNext = defer<void>();
    await guest.route("**/api/v1/room/search?**", async (route) => {
      const params = new URL(route.request().url()).searchParams;
      if (params.get("q") === "dan") {
        if (params.get("show") === "0") {
          await fulfillSearch(route, {
            ...searchPage("dan", [stale]),
            next_show: 2,
          });
          return;
        }
        moreStarted.resolve();
        await releaseMore.promise;
        await fulfillSearch(route, searchPage("dan", [stale, bohemian])).catch(
          () => {},
        );
        moreDone.resolve();
        return;
      }
      nextStarted.resolve();
      await releaseNext.promise;
      await fulfillSearch(route, searchPage("dancing", [dancing])).catch(
        () => {},
      );
    });

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    const staleAdd = guest.getByRole("button", {
      name: "Add Stale Dan to the queue",
    });
    const more = guest.getByRole("button", { name: "More", exact: true });
    await box.fill("dan");
    await guest.clock.fastForward(350);
    await expect(staleAdd).toBeVisible();
    await more.click();
    await moreStarted.promise;
    await expect(staleAdd).toBeVisible(); // Paging the same query keeps its hits.

    await box.fill("dancing");
    await expect(staleAdd).toHaveCount(0);
    await expect(more).toHaveCount(0);

    releaseMore.resolve();
    await moreDone.promise;
    await guest.clock.fastForward(350);
    await nextStarted.promise;
    await expect(staleAdd).toHaveCount(0);
    await expect(
      guest.getByRole("button", { name: "Add Bohemian Rhapsody to the queue" }),
    ).toHaveCount(0);

    releaseNext.resolve();
    await expect(
      guest.getByRole("button", { name: "Add Dancing Queen to the queue" }),
    ).toBeVisible();
  } finally {
    await guest.close();
  }
});

test("a late Add leaves a newer search on screen", async ({
  page: host,
  browser,
}) => {
  const invite = await startEmptyParty(host);
  const guest = await browser.newPage(REDUCED_MOTION);
  try {
    await guest.route("**/api/v1/room/search?**", async (route) => {
      const query = new URL(route.request().url()).searchParams.get("q") ?? "";
      const results = query.toLowerCase().includes("bohemian")
        ? [bohemian]
        : [dancing];
      await fulfillSearch(route, searchPage(query, results));
    });
    await joinGuest(guest, invite, "Ada Add");

    const box = guest.getByRole("searchbox", { name: "Find a song" });
    await box.fill("dancing");
    const addDancing = guest.getByRole("button", {
      name: "Add Dancing Queen to the queue",
    });
    await expect(addDancing).toBeVisible();

    const write = await holdWrite(guest, "**/api/v1/room/requests");
    await addDancing.click();
    await write.started;

    // A newer search finishes while the Add is still in flight.
    await box.fill("bohemian");
    const addBohemian = guest.getByRole("button", {
      name: "Add Bohemian Rhapsody to the queue",
    });
    await expect(addBohemian).toBeVisible();

    await write.release();
    await expect(
      guest
        .getByRole("status")
        .filter({ hasText: "Added Dancing Queen to the queue." }),
    ).toBeVisible();

    // The late Add keeps the newer query and its results.
    await expect(box).toHaveValue("bohemian");
    await expect(addBohemian).toBeVisible();
  } finally {
    await guest.close();
  }
});
