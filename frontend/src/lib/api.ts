import type {
  AddRequest,
  AddResponse,
  ErrorBody,
  HostLoginRequest,
  HostState,
  InviteResponse,
  JoinRequest,
  LyricLine,
  LyricLineRequest,
  NowLyrics,
  NowPlaying,
  OutputsResponse,
  PasteLyricsRequest,
  QueueEntry,
  RoomState,
  SearchResponse,
  SearchResult,
  SessionResponse,
  SkipRequest,
  StageQRRequest,
  StageQueue,
  StageState,
  StageTrack,
} from "./api-types";
import type { Line, Payload, Word } from "./lyric-types.js";

// One same-origin transport for every /api/v1 call. Components never fetch:
// the path, method, encoding and success/error types stay together here.
const API = "/api/v1";

/**
 * ApiError is every failed call after the boundary narrowed it. `status` is 0
 * when no response arrived at all, so a network failure is never mistaken for
 * a server rejection.
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

type Parser<T> = (value: unknown) => T | null;

const BAD_RESPONSE = "The server sent an unexpected response.";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

export function isAbortError(err: unknown): boolean {
  return err instanceof ApiError && err.code === "aborted";
}

function parseErrorBody(value: unknown): ErrorBody | null {
  if (!isRecord(value) || typeof value.code !== "string" || typeof value.message !== "string") {
    return null;
  }
  return { code: value.code, message: value.message };
}

function isCount(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

/** Opaque ids and revisions arrive as decimal strings so JS never rounds them. */
function isDecimal(value: unknown): value is string {
  return typeof value === "string" && /^(0|[1-9][0-9]*)$/.test(value);
}

function isEntryState(value: unknown): value is "current" | "waiting" {
  return value === "current" || value === "waiting";
}

function isPartyState(value: unknown): value is "idle" | "running" | "paused" {
  return value === "idle" || value === "running" || value === "paused";
}

function parseSearchResult(value: unknown): SearchResult | null {
  if (!isRecord(value)) {
    return null;
  }
  const { provider, track_id, title, artist, album, duration_ms, cover_url } = value;
  if (
    typeof provider !== "string" ||
    typeof track_id !== "string" ||
    typeof title !== "string" ||
    typeof artist !== "string" ||
    typeof album !== "string" ||
    typeof cover_url !== "string" ||
    !isCount(duration_ms)
  ) {
    return null;
  }
  return { provider, track_id, title, artist, album, duration_ms, cover_url };
}

// Results are narrowed one by one: an array of anything is not a search page.
function parseSearchResponse(value: unknown): SearchResponse | null {
  if (!isRecord(value) || typeof value.query !== "string" || !isCount(value.next_show) || !Array.isArray(value.results)) {
    return null;
  }
  const results: SearchResult[] = [];
  for (const hit of value.results) {
    const parsed = parseSearchResult(hit);
    if (parsed === null) {
      return null;
    }
    results.push(parsed);
  }
  return { query: value.query, results, next_show: value.next_show };
}

function parseQueueEntry(value: unknown): QueueEntry | null {
  if (!isRecord(value)) {
    return null;
  }
  const { entry_id, guest, title, artist, cover_url, state, boosted, mine, can_boost, can_remove } = value;
  const { lyrics, can_paste } = value;
  if (
    !isDecimal(entry_id) ||
    typeof guest !== "string" ||
    typeof title !== "string" ||
    typeof artist !== "string" ||
    typeof cover_url !== "string" ||
    !isEntryState(state) ||
    typeof boosted !== "boolean" ||
    typeof mine !== "boolean" ||
    typeof can_boost !== "boolean" ||
    typeof can_remove !== "boolean" ||
    !isLyricBadge(lyrics) ||
    typeof can_paste !== "boolean"
  ) {
    return null;
  }
  return { entry_id, guest, title, artist, cover_url, state, boosted, mine, can_boost, can_remove, lyrics, can_paste };
}

/** The queue badge vocabulary Go decides: synced, plain, missing, or nothing yet. */
function isLyricBadge(value: unknown): value is "synced" | "plain" | "missing" | "" {
  return value === "synced" || value === "plain" || value === "missing" || value === "";
}

function parseLyricLine(value: unknown): LyricLine | null {
  if (!isRecord(value) || typeof value.start !== "number" || !Number.isFinite(value.start) || typeof value.text !== "string") {
    return null;
  }
  return { start: value.start, text: value.text };
}

function parseNowLyrics(value: unknown): NowLyrics | null {
  if (!isRecord(value) || typeof value.status !== "string" || typeof value.credit !== "string") {
    return null;
  }
  if (!isCount(value.cursor) || typeof value.can_edit !== "boolean") {
    return null;
  }
  if (!Array.isArray(value.lines) || !Array.isArray(value.plain)) {
    return null;
  }
  const lines: LyricLine[] = [];
  for (const line of value.lines) {
    const parsed = parseLyricLine(line);
    if (parsed === null) {
      return null;
    }
    lines.push(parsed);
  }
  const plain: string[] = [];
  for (const line of value.plain) {
    if (typeof line !== "string") {
      return null;
    }
    plain.push(line);
  }
  return { status: value.status, lines, plain, cursor: value.cursor, credit: value.credit, can_edit: value.can_edit };
}

function parseNowPlaying(value: unknown): NowPlaying | null {
  if (!isRecord(value)) {
    return null;
  }
  const { play_id, entry_id, title, artist, album, cover_url, requester, duration_ms, playing, position } = value;
  if (
    !isDecimal(play_id) ||
    !isDecimal(entry_id) ||
    typeof title !== "string" ||
    typeof artist !== "string" ||
    typeof album !== "string" ||
    typeof cover_url !== "string" ||
    typeof requester !== "string" ||
    !isCount(duration_ms) ||
    typeof playing !== "boolean" ||
    typeof position !== "number" ||
    !Number.isFinite(position)
  ) {
    return null;
  }
  const lyrics = parseNowLyrics(value.lyrics);
  if (lyrics === null) {
    return null;
  }
  return {
    play_id,
    entry_id,
    title,
    artist,
    album,
    cover_url,
    requester,
    duration_ms,
    playing,
    position,
    lyrics,
  };
}

/**
 * parseRoomState narrows the snapshot. Tygo renders Go's `*NowPlaying` as an
 * optional field while Go writes an explicit null, so a null song is omitted
 * here: read `state.now` as `NowPlaying | undefined`.
 */
function parseRoomState(value: unknown): RoomState | null {
  if (!isRecord(value) || !isDecimal(value.revision) || typeof value.name !== "string" || !isPartyState(value.state)) {
    return null;
  }
  if (typeof value.boost_spent !== "boolean" || !Array.isArray(value.queue) || !Array.isArray(value.missing_lyrics)) {
    return null;
  }
  const queue: QueueEntry[] = [];
  for (const row of value.queue) {
    const parsed = parseQueueEntry(row);
    if (parsed === null) {
      return null;
    }
    queue.push(parsed);
  }
  const missing: string[] = [];
  for (const id of value.missing_lyrics) {
    if (!isDecimal(id)) {
      return null;
    }
    missing.push(id);
  }
  const state: RoomState = {
    revision: value.revision,
    name: value.name,
    state: value.state,
    boost_spent: value.boost_spent,
    queue,
    missing_lyrics: missing,
  };
  if (value.now !== null && value.now !== undefined) {
    const now = parseNowPlaying(value.now);
    if (now === null) {
      return null;
    }
    state.now = now;
  }
  return state;
}

function parseAddResponse(value: unknown): AddResponse | null {
  if (!isRecord(value) || typeof value.entry_id !== "string" || typeof value.title !== "string") {
    return null;
  }
  return { entry_id: value.entry_id, title: value.title };
}

function parseSessionResponse(value: unknown): SessionResponse | null {
  if (
    !isRecord(value) ||
    typeof value.host !== "boolean" ||
    typeof value.guest !== "boolean" ||
    typeof value.name !== "string"
  ) {
    return null;
  }
  return { host: value.host, guest: value.guest, name: value.name };
}

function parseInviteResponse(value: unknown): InviteResponse | null {
  if (!isRecord(value) || typeof value.joined !== "boolean" || typeof value.name !== "string") {
    return null;
  }
  return { joined: value.joined, name: value.name };
}

function parseOutputChoices(value: unknown): OutputsResponse | null {
  if (!isRecord(value) || typeof value.current_id !== "string" || !Array.isArray(value.outputs)) {
    return null;
  }
  const outputs: OutputsResponse["outputs"] = [];
  for (const row of value.outputs) {
    if (!isRecord(row) || typeof row.id !== "string" || typeof row.label !== "string" || typeof row.selected !== "boolean") {
      return null;
    }
    outputs.push({ id: row.id, label: row.label, selected: row.selected });
  }
  return { current_id: value.current_id, outputs };
}

/**
 * parseHostState narrows the console snapshot. An inactive console has no
 * invite and no song; an active one carries the party state Go reported. As
 * with the room, Tygo renders `*NowPlaying` as an optional field while Go
 * writes an explicit null.
 */
function parseHostState(value: unknown): HostState | null {
  if (!isRecord(value) || !isDecimal(value.revision) || typeof value.active !== "boolean") {
    return null;
  }
  const { state, invite_url, invite_qr, output, output_id, output_ready } = value;
  if (
    typeof state !== "string" ||
    typeof invite_url !== "string" ||
    typeof invite_qr !== "string" ||
    typeof output !== "string" ||
    typeof output_id !== "string" ||
    typeof output_ready !== "boolean" ||
    !Array.isArray(value.queue)
  ) {
    return null;
  }
  if (value.active ? !isPartyState(state) : state !== "") {
    return null;
  }
  const queue: QueueEntry[] = [];
  for (const row of value.queue) {
    const parsed = parseQueueEntry(row);
    if (parsed === null) {
      return null;
    }
    queue.push(parsed);
  }
  const host: HostState = {
    revision: value.revision,
    active: value.active,
    state,
    invite_url,
    invite_qr,
    output,
    output_id,
    output_ready,
    queue,
  };
  if (value.now !== null && value.now !== undefined) {
    const now = parseNowPlaying(value.now);
    if (now === null) {
      return null;
    }
    host.now = now;
  }
  return host;
}

async function send(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(API + path, { ...init, credentials: "same-origin" });
  } catch (err) {
    // A cancelled request is not an outage: the caller meant to drop it.
    if (init.signal?.aborted === true || (isRecord(err) && err.name === "AbortError")) {
      throw new ApiError(0, "aborted", "The request was cancelled.");
    }
    throw new ApiError(0, "network", "Could not reach the party server.");
  }
}

// failureOf is the typed refusal of a non-2xx answer; a proxy's HTML page is
// never mistaken for a server message.
async function failureOf(response: Response): Promise<ApiError> {
  const json = (response.headers.get("content-type") ?? "").startsWith("application/json");
  const body: unknown = json ? await response.json().catch(() => null) : null;
  const failure = parseErrorBody(body);
  return new ApiError(response.status, failure?.code ?? "bad_response", failure?.message ?? BAD_RESPONSE);
}

async function call<T>(path: string, init: RequestInit, parse: Parser<T>): Promise<T> {
  const response = await send(path, init);
  if (!response.ok) {
    throw await failureOf(response);
  }
  const json = (response.headers.get("content-type") ?? "").startsWith("application/json");
  // A proxy or an outage can answer with HTML; never parse it as a body.
  const body: unknown = json ? await response.json().catch(() => null) : null;
  if (!json) {
    throw new ApiError(response.status, "bad_response", BAD_RESPONSE);
  }
  const parsed = parse(body);
  if (parsed === null) {
    throw new ApiError(response.status, "bad_response", BAD_RESPONSE);
  }
  return parsed;
}

// callVoid is a write whose success carries no body: 204 is the accepted answer.
async function callVoid(path: string, init: RequestInit): Promise<void> {
  const response = await send(path, init);
  if (!response.ok) {
    throw await failureOf(response);
  }
}

/** One page of catalog hits; `show` is how many the caller already has. */
export function searchSongs(query: string, show: number, signal?: AbortSignal): Promise<SearchResponse> {
  const params = new URLSearchParams({ q: query, show: String(show) });
  return call(
    `/room/search?${params.toString()}`,
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseSearchResponse,
  );
}

/** Queues one catalog track and returns the decimal entry id it was given. */
export function addRequest(trackID: string): Promise<AddResponse> {
  const body: AddRequest = { track_id: trackID };
  return call(
    "/room/requests",
    {
      method: "POST",
      headers: { accept: "application/json", "content-type": "application/json" },
      body: JSON.stringify(body),
    },
    parseAddResponse,
  );
}

/**
 * getRoomState reads the whole guest room at one revision. The signal cancels a
 * read the page no longer needs, such as one overtaken by a local write.
 */
export function getRoomState(signal?: AbortSignal): Promise<RoomState> {
  return call(
    "/room/state",
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseRoomState,
  );
}

/**
 * boostRequest spends the guest's one boost on their own waiting entry. Go
 * decides whether that is allowed; the response is the refreshed snapshot, so
 * the acting page does not wait for a push.
 */
export function boostRequest(entryID: string): Promise<RoomState> {
  return call(
    `/room/requests/${encodeURIComponent(entryID)}/boost`,
    { method: "POST", headers: { accept: "application/json" } },
    parseRoomState,
  );
}

/** Who this browser is. The host and guest places are reported separately. */
export function getSession(signal?: AbortSignal): Promise<SessionResponse> {
  return call(
    "/session",
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseSessionResponse,
  );
}

/** Whether the invite is current, and whether this browser already joined it. */
export function getInvite(invite: string, signal?: AbortSignal): Promise<InviteResponse> {
  return call(
    `/invites/${encodeURIComponent(invite)}`,
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseInviteResponse,
  );
}

/** Claims a guest name for this invite; the cookie is set by the response. */
export function joinParty(invite: string, name: string): Promise<SessionResponse> {
  const body: JoinRequest = { name };
  return call(
    `/invites/${encodeURIComponent(invite)}/join`,
    {
      method: "POST",
      headers: { accept: "application/json", "content-type": "application/json" },
      body: JSON.stringify(body),
    },
    parseSessionResponse,
  );
}

/** Signs this browser in as the host; the secret is sent in the body only. */
export function hostLogin(secret: string): Promise<SessionResponse> {
  const body: HostLoginRequest = { secret };
  return call(
    "/host/login",
    {
      method: "POST",
      headers: { accept: "application/json", "content-type": "application/json" },
      body: JSON.stringify(body),
    },
    parseSessionResponse,
  );
}

/** One host mutation's JSON body, or no body at all. */
function hostPost(path: string, body?: unknown): Promise<HostState> {
  return call(
    path,
    {
      method: "POST",
      headers: {
        accept: "application/json",
        ...(body === undefined ? {} : { "content-type": "application/json" }),
      },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    },
    parseHostState,
  );
}

/** The console snapshot at one revision; the signal cancels a read on unmount. */
export function getHostState(signal?: AbortSignal): Promise<HostState> {
  return call(
    "/host/state",
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseHostState,
  );
}

/** The player list, fetched separately because listing may call the provider. */
export function getHostOutputs(signal?: AbortSignal): Promise<OutputsResponse> {
  return call(
    "/host/outputs",
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseOutputChoices,
  );
}

/** Switches the room output by player id, never by its display name. */
export function selectHostOutput(outputID: string): Promise<HostState> {
  return hostPost("/host/output", { output_id: outputID });
}

/** Starts the party; Go refuses while a configured provider has no player. */
export function startHostParty(): Promise<HostState> {
  return hostPost("/host/party");
}

/** Starts or resumes the current song. */
export function playHost(): Promise<HostState> {
  return hostPost("/host/play");
}

/** Pauses the current song. */
export function pauseHost(): Promise<HostState> {
  return hostPost("/host/pause");
}

/**
 * Skips exactly the attempt the console showed. A missing or malformed attempt
 * is refused locally instead of falling back to whatever is current: that
 * fallback would consume the next song after a stale view.
 */
export function skipHost(playID: string): Promise<HostState> {
  if (!isDecimal(playID) || playID === "0") {
    return Promise.reject(new ApiError(0, "stale_attempt", "The song changed. Check the current song, then press Skip again."));
  }
  const body: SkipRequest = { play_id: playID };
  return hostPost("/host/skip", body);
}

/** Ends the party and its guest data; the response is the no-party console. */
export function endHostParty(): Promise<HostState> {
  return hostPost("/host/end");
}

/** Drops one waiting request; a row that already played is a stale conflict. */
export function removeHostEntry(entryID: string): Promise<HostState> {
  return call(
    `/host/requests/${encodeURIComponent(entryID)}`,
    { method: "DELETE", headers: { accept: "application/json" } },
    parseHostState,
  );
}

/**
 * pasteLyrics saves text for exactly the named entry. Go decides whether this
 * caller may edit that song; the accepted answer carries no body and the page
 * rereads its snapshot instead of retrying the write.
 */
export function pasteLyrics(entryID: string, text: string): Promise<void> {
  if (!isDecimal(entryID) || entryID === "0") {
    return Promise.reject(new ApiError(0, "entry_gone", "That song already moved on."));
  }
  const body: PasteLyricsRequest = { entry_id: entryID, text };
  return callVoid("/lyrics/paste", {
    method: "POST",
    headers: { accept: "application/json", "content-type": "application/json" },
    body: JSON.stringify(body),
  });
}

/**
 * stepLyricLine moves the manual line of exactly the attempt on screen. A
 * missing or stale attempt is refused locally instead of stepping whichever
 * song is current by the time the request lands.
 */
export function stepLyricLine(playID: string, direction: 1 | -1): Promise<void> {
  if (!isDecimal(playID) || playID === "0") {
    return Promise.reject(new ApiError(0, "stale_attempt", "That song already changed. Check the current song, then try again."));
  }
  const body: LyricLineRequest = { play_id: playID, direction };
  return callVoid("/lyrics/line", {
    method: "POST",
    headers: { accept: "application/json", "content-type": "application/json" },
    body: JSON.stringify(body),
  });
}

/**
 * getStageState reads one poll of the room display. `since` and `play` name the
 * attempt and lyric revision already on screen: Go then omits the unchanged
 * lyric text instead of resending it on every poll.
 */
export function getStageState(since: string, play: string, signal?: AbortSignal): Promise<StageState> {
  const params = new URLSearchParams({ since, play });
  return call(
    `/stage/state?${params.toString()}`,
    { method: "GET", headers: { accept: "application/json" }, ...(signal === undefined ? {} : { signal }) },
    parseStageState,
  );
}

/**
 * saveStageQR stores where the host left the invite QR. An accepted save carries
 * no body; a refused one is a typed error the stage can ignore, because the
 * display keeps the placement it already shows.
 */
export function saveStageQR(geometry: { x: number; y: number; size: number }): Promise<void> {
  const body: StageQRRequest = { x: geometry.x, y: geometry.y, size: geometry.size };
  return callVoid("/stage/qr", {
    method: "POST",
    headers: { accept: "application/json", "content-type": "application/json" },
    body: JSON.stringify(body),
  });
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function parseStageWord(value: unknown): Word | null {
  if (!isRecord(value) || !isFiniteNumber(value.start) || typeof value.text !== "string") {
    return null;
  }
  if (value.end === undefined) {
    return { start: value.start, text: value.text };
  }
  return isFiniteNumber(value.end) ? { start: value.start, end: value.end, text: value.text } : null;
}

function parseStageLine(value: unknown): Line | null {
  if (!isRecord(value) || !isFiniteNumber(value.start) || typeof value.text !== "string") {
    return null;
  }
  const line: Line = { start: value.start, text: value.text };
  if (value.end !== undefined) {
    if (!isFiniteNumber(value.end)) {
      return null;
    }
    line.end = value.end;
  }
  if (value.group !== undefined) {
    if (typeof value.group !== "number" || !Number.isSafeInteger(value.group)) {
      return null;
    }
    line.group = value.group;
  }
  if (value.words !== undefined) {
    if (!Array.isArray(value.words)) {
      return null;
    }
    const words: Word[] = [];
    for (const raw of value.words) {
      const word = parseStageWord(raw);
      if (word === null) {
        return null;
      }
      words.push(word);
    }
    line.words = words;
  }
  return line;
}

/** parseStageLyrics narrows the generated lyric payload the stage renders. */
function parseStageLyrics(value: unknown): Payload | null {
  if (!isRecord(value) || typeof value.status !== "string") {
    return null;
  }
  const payload: Payload = { status: value.status };
  if (value.lines !== undefined && value.lines !== null) {
    if (!Array.isArray(value.lines)) {
      return null;
    }
    const lines: Line[] = [];
    for (const raw of value.lines) {
      const line = parseStageLine(raw);
      if (line === null) {
        return null;
      }
      lines.push(line);
    }
    payload.lines = lines;
  }
  if (value.plain !== undefined && value.plain !== null) {
    if (typeof value.plain !== "string") {
      return null;
    }
    payload.plain = value.plain;
  }
  if (value.words !== undefined) {
    if (typeof value.words !== "boolean") {
      return null;
    }
    payload.words = value.words;
  }
  for (const key of ["credit", "credit_url", "source"] as const) {
    const raw = value[key];
    if (raw === undefined || raw === null) {
      continue;
    }
    if (typeof raw !== "string") {
      return null;
    }
    payload[key] = raw;
  }
  return payload;
}

/** A saved QR coordinate is a pixel offset, or -1 when the host never set it. */
function isQrPixels(value: unknown): value is number {
  return value === -1 || isCount(value);
}

function parseStageTrack(value: unknown): StageTrack | null {
  if (!isRecord(value)) {
    return null;
  }
  const { title, artist, requester, cover_url } = value;
  if (
    typeof title !== "string" ||
    typeof artist !== "string" ||
    typeof requester !== "string" ||
    typeof cover_url !== "string" ||
    !isCount(value.duration_ms)
  ) {
    return null;
  }
  return { title, artist, requester, duration_ms: value.duration_ms, cover_url };
}

function parseStageQueue(value: unknown): StageQueue | null {
  if (!isRecord(value)) {
    return null;
  }
  const { name, title, artist, cover_url, boosted, current } = value;
  if (
    typeof name !== "string" ||
    typeof title !== "string" ||
    typeof artist !== "string" ||
    typeof cover_url !== "string" ||
    typeof boosted !== "boolean" ||
    typeof current !== "boolean" ||
    !isCount(value.position)
  ) {
    return null;
  }
  return { name, title, artist, cover_url, boosted, current, position: value.position };
}

/**
 * parseStageState narrows one stage poll. Every revision is a decimal string,
 * so the renderer compares them exactly; an omitted idle or track part is null
 * on the wire and absent here, exactly as Tygo renders Go's ``*T``.
 */
function parseStageState(value: unknown): StageState | null {
  if (!isRecord(value)) {
    return null;
  }
  const { revision, play_id, lyrics_revision, cursor_revision } = value;
  if (!isDecimal(revision) || !isDecimal(play_id) || !isDecimal(lyrics_revision) || !isDecimal(cursor_revision)) {
    return null;
  }
  const { state, output, qr } = value;
  if (
    typeof state !== "string" ||
    typeof output !== "string" ||
    typeof qr !== "string" ||
    typeof value.playing !== "boolean" ||
    !isFiniteNumber(value.position) ||
    !isCount(value.sampled_at) ||
    typeof value.manual !== "boolean" ||
    !isCount(value.cursor) ||
    !isQrPixels(value.qr_x) ||
    !isQrPixels(value.qr_y) ||
    !isQrPixels(value.qr_size) ||
    !Array.isArray(value.queue)
  ) {
    return null;
  }
  const queue: StageQueue[] = [];
  for (const row of value.queue) {
    const parsed = parseStageQueue(row);
    if (parsed === null) {
      return null;
    }
    queue.push(parsed);
  }
  const snapshot: StageState = {
    revision,
    play_id,
    state,
    playing: value.playing,
    position: value.position,
    sampled_at: value.sampled_at,
    output,
    qr,
    qr_x: value.qr_x,
    qr_y: value.qr_y,
    qr_size: value.qr_size,
    lyrics_revision,
    manual: value.manual,
    cursor: value.cursor,
    cursor_revision,
    queue,
  };
  if (value.idle !== null && value.idle !== undefined) {
    if (!isRecord(value.idle) || typeof value.idle.join_url !== "string" || typeof value.idle.qr !== "string") {
      return null;
    }
    snapshot.idle = { join_url: value.idle.join_url, qr: value.idle.qr };
  }
  if (value.track !== null && value.track !== undefined) {
    const track = parseStageTrack(value.track);
    if (track === null) {
      return null;
    }
    snapshot.track = track;
  }
  if (value.lyrics !== null && value.lyrics !== undefined) {
    const lyrics = parseStageLyrics(value.lyrics);
    if (lyrics === null) {
      return null;
    }
    snapshot.lyrics = lyrics;
  }
  return snapshot;
}

/**
 * describeEntryError turns an entry-screen failure into the one sentence shown
 * under the form. Stable codes are mapped here, not parsed from messages: the
 * server's own message already explains a name or secret refusal.
 */
export function describeEntryError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return "Something went wrong. Try again.";
  }
  switch (err.code) {
    case "network":
      return "Could not reach the party server.";
    case "bad_response":
      return "The server sent an unexpected response.";
    case "rate_limited":
      return "Too many attempts. Wait a minute and try again.";
    case "invalid_invite":
      return "That invite link is not valid. Ask your host for a fresh QR.";
    default:
      return err.message;
  }
}
