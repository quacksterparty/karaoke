import { expect, test, type Page } from "@playwright/test";

const accent = "rgb(129, 140, 248)";
const synced = "rgb(74, 222, 128)";
const plain = "rgb(251, 146, 60)";
const danger = "rgb(248, 113, 113)";

function queueRow(page: Page, title: string) {
  return page.getByRole("listitem").filter({ has: page.getByText(title, { exact: true }) });
}

async function addSong(page: Page, title: string): Promise<void> {
  await page.getByRole("searchbox", { name: "Find a song" }).fill(title);
  await page.getByRole("button", { name: `Add ${title} to the queue`, exact: true }).click();
}

test("host and guest keep queue cues, toasts, and independently scrolling lyrics", async ({ page: host, browser, contextOptions }) => {
  const guest = await browser.newPage(contextOptions);
  try {
    await host.goto("/host");
    await host.getByLabel("Host secret").fill("browser-test");
    await host.getByRole("button", { name: "Sign in" }).click();
    await host.getByRole("button", { name: "Start a party" }).click();
    await expect(host.getByRole("status")).toHaveText("Party started.");

    const invite = await host.getByRole("link", { name: /\/join\// }).getAttribute("href");
    if (!invite) throw new Error("The new party did not expose a guest invite.");
    await guest.goto(invite);
    await guest.getByLabel("Your name").fill("Browser test singer with a name");
    await guest.getByRole("button", { name: "Join the queue" }).click();
    await expect(guest).toHaveURL(/\/room$/);

    await addSong(guest, "Dancing Queen");
    const addToast = guest.getByRole("status").filter({ hasText: "Added Dancing Queen to the queue." });
    await expect(addToast).toBeVisible();
    await expect(addToast.locator("xpath=../..")).toHaveCSS("position", "fixed");
    for (const page of [guest, host]) {
      const row = queueRow(page, "Dancing Queen");
      await expect(row).toHaveCSS("outline-style", "solid");
      await expect(row).toHaveCSS("outline-color", accent);
      await expect(row.getByTitle("Synced lyrics", { exact: true })).toHaveCSS("color", synced);
    }

    await addSong(guest, "Dancing Queen");
    const duplicate = guest.getByRole("alert").filter({ hasText: "That song is already in the queue." });
    await expect(duplicate).toBeVisible();
    await expect(duplicate).toHaveCSS("border-left-color", danger);

    await addSong(guest, "Bohemian Rhapsody");
    await guest.getByRole("button", { name: "Boost Bohemian Rhapsody to the front of the queue" }).click();
    await expect(guest.getByRole("status").filter({ hasText: "Your song moved to the front of the queue." })).toBeVisible();
    for (const page of [guest, host]) {
      await expect(queueRow(page, "Bohemian Rhapsody").getByText("boosted")).toHaveCSS("color", accent);
    }

    // A long singer name must not squeeze the title out of a phone-sized row.
    const title = queueRow(host, "Bohemian Rhapsody").getByText("Bohemian Rhapsody", { exact: true });
    expect((await title.boundingBox())?.width).toBeGreaterThan(120);

    // Give the playing song enough deterministic lines to overflow a phone screen.
    const stateResponse = await host.request.get("/api/v1/host/state");
    await expect(stateResponse).toBeOK();
    const state: unknown = await stateResponse.json();
    if (typeof state !== "object" || state === null || !("now" in state)
      || typeof state.now !== "object" || state.now === null
      || !("entry_id" in state.now) || typeof state.now.entry_id !== "string"
      || !("play_id" in state.now) || typeof state.now.play_id !== "string") {
      throw new Error("Expected a playing entry and attempt.");
    }
    const headers = { Origin: new URL(invite).origin };
    const text = Array.from({ length: 42 }, (_, i) => `Browser test lyric ${i + 1}`).join("\n");
    const paste = await host.request.post("/api/v1/lyrics/paste", {
      headers, data: { entry_id: state.now.entry_id, text },
    });
    expect(paste.status()).toBe(204);

    const lyrics = (page: Page) => page.locator("#phone-lyrics");
    const before = [];
    for (const page of [guest, host]) {
      await expect(queueRow(page, "Dancing Queen").getByTitle("Plain lyrics, one line at a time")).toHaveCSS("color", plain);
      await expect(lyrics(page).locator(".active")).toHaveText("Browser test lyric 1");
      before.push(await page.evaluate(() => window.scrollY));
    }

    for (let i = 0; i < 24; i++) {
      const step = await host.request.post("/api/v1/lyrics/line", {
        headers, data: { play_id: state.now.play_id, direction: 1 },
      });
      expect(step.status()).toBe(204);
    }
    for (const [index, page] of [guest, host].entries()) {
      const panel = lyrics(page);
      await expect(panel.locator(".active")).toHaveText("Browser test lyric 25");
      await expect.poll(() => panel.evaluate((element) => {
        const line = element.querySelector(".active")?.getBoundingClientRect();
        const box = element.getBoundingClientRect();
        return element.scrollTop > 0 && line !== undefined
          && line.top >= box.top - 1 && line.bottom <= box.bottom + 1;
      })).toBe(true);
      expect(await page.evaluate(() => window.scrollY)).toBe(before[index]);
    }
  } finally {
    await guest.close();
  }
});
