CREATE TABLE IF NOT EXISTS party (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  invite TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL DEFAULT 'idle' CHECK (state IN ('idle', 'running', 'paused')),
  current_entry INTEGER,
  active_play INTEGER NOT NULL DEFAULT 0,
  lyric_line INTEGER NOT NULL DEFAULT 0,
  cursor_rev INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS guest (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  party_id INTEGER NOT NULL REFERENCES party(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  name_key TEXT NOT NULL,
  boost_spent INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE (party_id, name_key)
);

CREATE TABLE IF NOT EXISTS session (
  token_hash BLOB PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('guest', 'host')),
  party_id INTEGER,
  guest_id INTEGER,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS entry (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  party_id INTEGER NOT NULL REFERENCES party(id) ON DELETE CASCADE,
  guest_id INTEGER NOT NULL REFERENCES guest(id),
  provider TEXT NOT NULL,
  track_id TEXT NOT NULL,
  title TEXT NOT NULL,
  artist TEXT NOT NULL,
  album TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  cover_url TEXT NOT NULL DEFAULT '',
  lyric_text TEXT NOT NULL DEFAULT '',
  lyric_status TEXT NOT NULL DEFAULT '',
  lyric_json TEXT NOT NULL DEFAULT '',
  lyric_credit TEXT NOT NULL DEFAULT '',
  lyric_rev INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'current', 'finished', 'skipped', 'removed')),
  boost_seq INTEGER,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE UNIQUE INDEX IF NOT EXISTS entry_active_track ON entry (party_id, provider, track_id)
  WHERE state IN ('waiting', 'current');

CREATE TABLE IF NOT EXISTS output (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  player_id TEXT NOT NULL,
  name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS setting (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
