package store

const schemaSQL = `
CREATE TABLE IF NOT EXISTS vault_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
	slug         TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	description  TEXT NOT NULL DEFAULT '',
	instructions TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT 'active',
	device_id    TEXT NOT NULL DEFAULT 'local',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	hlc          TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS items (
	id              TEXT PRIMARY KEY,
	kind            TEXT NOT NULL,
	workspace       TEXT NOT NULL DEFAULT 'default',
	path            TEXT NOT NULL DEFAULT '',
	scope           TEXT NOT NULL DEFAULT 'shared',
	entity          TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL,
	body            TEXT NOT NULL DEFAULT '',
	summary         TEXT NOT NULL DEFAULT '',
	properties_json TEXT NOT NULL DEFAULT '{}',
	tags_json       TEXT NOT NULL DEFAULT '[]',
	links_json      TEXT NOT NULL DEFAULT '[]',
	lang            TEXT NOT NULL DEFAULT 'id',
	importance      INTEGER NOT NULL DEFAULT 1,
	pinned          INTEGER NOT NULL DEFAULT 0,
	status          TEXT NOT NULL DEFAULT 'active',
	source          TEXT NOT NULL DEFAULT '',
	source_ref      TEXT NOT NULL DEFAULT '',
	supersedes      TEXT NOT NULL DEFAULT '',
	caption         TEXT NOT NULL DEFAULT '',
	ocr             TEXT NOT NULL DEFAULT '',
	mime            TEXT NOT NULL DEFAULT '',
	sha256          TEXT NOT NULL DEFAULT '',
	device_id       TEXT NOT NULL DEFAULT 'local',
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	hlc             TEXT NOT NULL,
	base_hlc        TEXT NOT NULL DEFAULT '',
	deleted_at      INTEGER NOT NULL DEFAULT 0,
	expires_at      INTEGER NOT NULL DEFAULT 0,
	hit_count       INTEGER NOT NULL DEFAULT 0,
	last_hit_at     INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_items_kind_status ON items(kind, status);
CREATE INDEX IF NOT EXISTS idx_items_path ON items(path);
CREATE INDEX IF NOT EXISTS idx_items_scope ON items(scope);
CREATE INDEX IF NOT EXISTS idx_items_entity ON items(entity);
CREATE INDEX IF NOT EXISTS idx_items_updated ON items(updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_items_hlc ON items(hlc);
CREATE INDEX IF NOT EXISTS idx_items_title_lower ON items(lower(title));

CREATE TABLE IF NOT EXISTS chunks (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id      TEXT NOT NULL,
	ord          INTEGER NOT NULL,
	anchor       TEXT NOT NULL,
	heading_path TEXT NOT NULL DEFAULT '',
	text         TEXT NOT NULL,
	token_est    INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY(item_id) REFERENCES items(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_chunks_item ON chunks(item_id, ord);

CREATE VIRTUAL TABLE IF NOT EXISTS items_fts USING fts5(
	item_id UNINDEXED,
	title,
	body,
	tags,
	entity,
	caption,
	ocr,
	path,
	tokenize='unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
	chunk_id UNINDEXED,
	item_id UNINDEXED,
	heading_path,
	text,
	tokenize='unicode61 remove_diacritics 2'
);

CREATE TABLE IF NOT EXISTS links (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	src_id      TEXT NOT NULL,
	dst_id      TEXT NOT NULL DEFAULT '',
	target_text TEXT NOT NULL,
	heading     TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL DEFAULT 'wikilink',
	context     TEXT NOT NULL DEFAULT '',
	FOREIGN KEY(src_id) REFERENCES items(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_links_src ON links(src_id);
CREATE INDEX IF NOT EXISTS idx_links_dst ON links(dst_id);
CREATE INDEX IF NOT EXISTS idx_links_target ON links(lower(target_text));

CREATE TABLE IF NOT EXISTS tags (
	item_id TEXT NOT NULL,
	tag     TEXT NOT NULL,
	PRIMARY KEY(item_id, tag),
	FOREIGN KEY(item_id) REFERENCES items(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_tags_tag ON tags(tag);

CREATE TABLE IF NOT EXISTS tasks (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id TEXT NOT NULL,
	line    INTEGER NOT NULL,
	done    INTEGER NOT NULL DEFAULT 0,
	text    TEXT NOT NULL,
	FOREIGN KEY(item_id) REFERENCES items(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_tasks_done ON tasks(done);
CREATE INDEX IF NOT EXISTS idx_tasks_item ON tasks(item_id);

CREATE TABLE IF NOT EXISTS blobs (
	sha256     TEXT PRIMARY KEY,
	mime       TEXT NOT NULL,
	size       INTEGER NOT NULL,
	name       TEXT NOT NULL DEFAULT '',
	caption    TEXT NOT NULL DEFAULT '',
	data       BLOB NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS item_blobs (
	item_id TEXT NOT NULL,
	sha256  TEXT NOT NULL,
	PRIMARY KEY(item_id, sha256)
);

CREATE TABLE IF NOT EXISTS vectors (
	owner_id   TEXT NOT NULL,
	owner_kind TEXT NOT NULL DEFAULT 'item', -- item | chunk
	embed_key  TEXT NOT NULL,
	dim        INTEGER NOT NULL,
	quant      TEXT NOT NULL DEFAULT 'int8', -- int8 | f32
	scale      REAL NOT NULL DEFAULT 1.0,
	data       BLOB NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY(owner_id, owner_kind, embed_key)
);
CREATE INDEX IF NOT EXISTS idx_vectors_key ON vectors(embed_key, owner_kind);

CREATE TABLE IF NOT EXISTS revisions (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id    TEXT NOT NULL,
	hlc        TEXT NOT NULL,
	device_id  TEXT NOT NULL,
	title      TEXT NOT NULL,
	body       TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_revisions_item ON revisions(item_id, hlc);

CREATE TABLE IF NOT EXISTS handoffs (
	id         TEXT PRIMARY KEY,
	workspace  TEXT NOT NULL DEFAULT 'default',
	scope      TEXT NOT NULL DEFAULT 'shared',
	device_id  TEXT NOT NULL,
	goal       TEXT NOT NULL,
	done       TEXT NOT NULL DEFAULT '',
	next_step  TEXT NOT NULL DEFAULT '',
	blockers   TEXT NOT NULL DEFAULT '',
	refs_json  TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	hlc        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_handoffs_hlc ON handoffs(hlc DESC);

CREATE TABLE IF NOT EXISTS events (
	event_id   TEXT PRIMARY KEY,
	hlc        TEXT NOT NULL,
	device_id  TEXT NOT NULL,
	op         TEXT NOT NULL,
	entity_id  TEXT NOT NULL,
	parent_hlc TEXT NOT NULL DEFAULT '',
	payload    BLOB NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_hlc ON events(hlc);
CREATE INDEX IF NOT EXISTS idx_events_entity ON events(entity_id);

CREATE TABLE IF NOT EXISTS sync_cursors (
	peer       TEXT PRIMARY KEY,
	last_hlc   TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS conflicts (
	id            TEXT PRIMARY KEY,
	item_id       TEXT NOT NULL,
	title         TEXT NOT NULL,
	kind          TEXT NOT NULL,
	local_hlc     TEXT NOT NULL,
	remote_hlc    TEXT NOT NULL,
	remote_device TEXT NOT NULL,
	local_body    TEXT NOT NULL,
	remote_body   TEXT NOT NULL,
	note          TEXT NOT NULL DEFAULT '',
	resolved      INTEGER NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_conflicts_resolved ON conflicts(resolved);
`
