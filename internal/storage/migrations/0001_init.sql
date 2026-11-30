CREATE TABLE clips (
    id                 INTEGER PRIMARY KEY,
    content            BLOB    NOT NULL,
    content_text       TEXT,
    content_type       TEXT    NOT NULL,
    mime               TEXT    NOT NULL,
    content_hash       TEXT    NOT NULL,
    source_application TEXT,
    source_hint        TEXT,
    created_at         TEXT    NOT NULL,
    last_seen_at       TEXT    NOT NULL,
    size_bytes         INTEGER NOT NULL,
    is_favorite        INTEGER NOT NULL DEFAULT 0,
    is_sensitive       INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_clips_created_at   ON clips(created_at);
CREATE INDEX idx_clips_last_seen_at ON clips(last_seen_at);
CREATE INDEX idx_clips_content_hash ON clips(content_hash);
CREATE INDEX idx_clips_content_type ON clips(content_type);

CREATE VIRTUAL TABLE clips_fts USING fts5(
    content_text,
    content = 'clips',
    content_rowid = 'id',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER clips_ai AFTER INSERT ON clips WHEN new.content_text IS NOT NULL BEGIN
    INSERT INTO clips_fts(rowid, content_text) VALUES (new.id, new.content_text);
END;

CREATE TRIGGER clips_ad AFTER DELETE ON clips WHEN old.content_text IS NOT NULL BEGIN
    INSERT INTO clips_fts(clips_fts, rowid, content_text) VALUES ('delete', old.id, old.content_text);
END;

CREATE TRIGGER clips_au AFTER UPDATE OF content_text ON clips BEGIN
    INSERT INTO clips_fts(clips_fts, rowid, content_text)
        SELECT 'delete', old.id, old.content_text WHERE old.content_text IS NOT NULL;
    INSERT INTO clips_fts(rowid, content_text)
        SELECT new.id, new.content_text WHERE new.content_text IS NOT NULL;
END;
