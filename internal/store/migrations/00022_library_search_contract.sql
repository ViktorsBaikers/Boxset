-- +goose Up
-- Library search contract. The old 00011 FTS document (one concatenated
-- document per title, trigram tokenizer) cannot answer one/two-codepoint input.
-- This migration keeps one normalized source per title and per active alias,
-- plus a per-title document for literal phrases and an exact prefix index for
-- one/two-codepoint input. Normalization is the sole Go helper
-- `boxset_search_normalize`; SQL never lowercases or decomposes text on its own.
--
-- The canonical title, title_alias and alias_generation rows, their alias
-- counts and the media-list revision triggers stay exactly as they are.

CREATE TABLE title_search_term (
    title_id INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    term     TEXT NOT NULL CHECK (length(term) BETWEEN 1 AND 4096),
    PRIMARY KEY (title_id, term)
) STRICT, WITHOUT ROWID;

-- One exact prefix row per title and one/two-codepoint prefix. The primary key
-- order is the answer order, so a short query never sorts.
CREATE TABLE title_search_short (
    prefix   TEXT NOT NULL CHECK (length(prefix) BETWEEN 1 AND 2),
    title_id INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    PRIMARY KEY (prefix, title_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE title_search_text (
    title_id INTEGER PRIMARY KEY REFERENCES title (id) ON DELETE CASCADE,
    text     TEXT NOT NULL
) STRICT;

CREATE VIRTUAL TABLE title_search_fts USING fts5 (
    text,
    content = 'title_search_text',
    content_rowid = 'title_id',
    tokenize = 'trigram'
);

-- +goose StatementBegin
CREATE TRIGGER title_search_text_ai AFTER INSERT ON title_search_text
BEGIN
    INSERT INTO title_search_fts (rowid, text) VALUES (NEW.title_id, NEW.text);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_text_ad AFTER DELETE ON title_search_text
BEGIN
    INSERT INTO title_search_fts (title_search_fts, rowid, text) VALUES ('delete', OLD.title_id, OLD.text);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_text_au AFTER UPDATE OF text ON title_search_text
BEGIN
    INSERT INTO title_search_fts (title_search_fts, rowid, text) VALUES ('delete', OLD.title_id, OLD.text);
    INSERT INTO title_search_fts (rowid, text) VALUES (NEW.title_id, NEW.text);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_title_ai AFTER INSERT ON title
BEGIN
    DELETE FROM title_search_term WHERE title_id = NEW.id;
    DELETE FROM title_search_short WHERE title_id = NEW.id;
    DELETE FROM title_search_text WHERE title_id = NEW.id;
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.id, boxset_search_normalize(NEW.name)
        WHERE boxset_search_normalize(NEW.name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id = NEW.id
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, NEW.id FROM (
            SELECT boxset_search_prefix(term, 1) AS p FROM title_search_term WHERE title_id = NEW.id
            UNION
            SELECT boxset_search_prefix(term, 2) FROM title_search_term WHERE title_id = NEW.id
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT NEW.id, group_concat(term, char(1)) FROM
            (SELECT term FROM title_search_term WHERE title_id = NEW.id ORDER BY term)
        HAVING count(*) > 0;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_title_ad AFTER DELETE ON title
BEGIN
    DELETE FROM title_search_text WHERE title_id = OLD.id;
    DELETE FROM title_search_short WHERE title_id = OLD.id;
    DELETE FROM title_search_term WHERE title_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_title_au AFTER UPDATE OF name ON title
WHEN OLD.name IS NOT NEW.name
BEGIN
    DELETE FROM title_search_term WHERE title_id = NEW.id;
    DELETE FROM title_search_short WHERE title_id = NEW.id;
    DELETE FROM title_search_text WHERE title_id = NEW.id;
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.id, boxset_search_normalize(NEW.name)
        WHERE boxset_search_normalize(NEW.name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id = NEW.id
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, NEW.id FROM (
            SELECT boxset_search_prefix(term, 1) AS p FROM title_search_term WHERE title_id = NEW.id
            UNION
            SELECT boxset_search_prefix(term, 2) FROM title_search_term WHERE title_id = NEW.id
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT NEW.id, group_concat(term, char(1)) FROM
            (SELECT term FROM title_search_term WHERE title_id = NEW.id ORDER BY term)
        HAVING count(*) > 0;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_alias_ai AFTER INSERT ON title_alias
WHEN NEW.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_term WHERE title_id = NEW.title_id;
    DELETE FROM title_search_short WHERE title_id = NEW.title_id;
    DELETE FROM title_search_text WHERE title_id = NEW.title_id;
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.title_id, boxset_search_normalize(name) FROM title
        WHERE id = NEW.title_id AND boxset_search_normalize(name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT NEW.title_id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id = NEW.title_id
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, NEW.title_id FROM (
            SELECT boxset_search_prefix(term, 1) AS p FROM title_search_term WHERE title_id = NEW.title_id
            UNION
            SELECT boxset_search_prefix(term, 2) FROM title_search_term WHERE title_id = NEW.title_id
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT NEW.title_id, group_concat(term, char(1)) FROM
            (SELECT term FROM title_search_term WHERE title_id = NEW.title_id ORDER BY term)
        HAVING count(*) > 0;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_alias_ad AFTER DELETE ON title_alias
WHEN OLD.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_term WHERE title_id = OLD.title_id;
    DELETE FROM title_search_short WHERE title_id = OLD.title_id;
    DELETE FROM title_search_text WHERE title_id = OLD.title_id;
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT OLD.title_id, boxset_search_normalize(name) FROM title
        WHERE id = OLD.title_id AND boxset_search_normalize(name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT OLD.title_id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id = OLD.title_id
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, OLD.title_id FROM (
            SELECT boxset_search_prefix(term, 1) AS p FROM title_search_term WHERE title_id = OLD.title_id
            UNION
            SELECT boxset_search_prefix(term, 2) FROM title_search_term WHERE title_id = OLD.title_id
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT OLD.title_id, group_concat(term, char(1)) FROM
            (SELECT term FROM title_search_term WHERE title_id = OLD.title_id ORDER BY term)
        HAVING count(*) > 0;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_alias_au AFTER UPDATE OF title_id, generation_id, alias ON title_alias
WHEN OLD.generation_id IS NULL OR NEW.generation_id IS NULL
    OR EXISTS (SELECT 1 FROM alias_generation WHERE id IN (OLD.generation_id, NEW.generation_id) AND state = 'active')
BEGIN
    DELETE FROM title_search_term WHERE title_id IN (OLD.title_id, NEW.title_id);
    DELETE FROM title_search_short WHERE title_id IN (OLD.title_id, NEW.title_id);
    DELETE FROM title_search_text WHERE title_id IN (OLD.title_id, NEW.title_id);
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT t.id, boxset_search_normalize(t.name) FROM title t
        WHERE t.id IN (OLD.title_id, NEW.title_id) AND boxset_search_normalize(t.name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT ta.title_id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id IN (OLD.title_id, NEW.title_id)
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, title_id FROM (
            SELECT boxset_search_prefix(term, 1) AS p, title_id FROM title_search_term WHERE title_id IN (OLD.title_id, NEW.title_id)
            UNION
            SELECT boxset_search_prefix(term, 2), title_id FROM title_search_term WHERE title_id IN (OLD.title_id, NEW.title_id)
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT title_id, group_concat(term, char(1)) FROM
            (SELECT title_id, term FROM title_search_term WHERE title_id IN (OLD.title_id, NEW.title_id) ORDER BY title_id, term)
        GROUP BY title_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_search_generation_au AFTER UPDATE OF state ON alias_generation
WHEN OLD.state <> NEW.state AND (OLD.state = 'active' OR NEW.state = 'active')
BEGIN
    DELETE FROM title_search_term WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
    DELETE FROM title_search_short WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
    DELETE FROM title_search_text WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT t.id, boxset_search_normalize(t.name) FROM title t
        WHERE t.id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id)
          AND boxset_search_normalize(t.name) <> '';
    INSERT OR IGNORE INTO title_search_term (title_id, term)
        SELECT ta.title_id, boxset_search_normalize(ta.alias)
        FROM title_alias ta
        WHERE ta.title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id)
          AND (ta.generation_id IS NULL OR EXISTS
              (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
          AND boxset_search_normalize(ta.alias) <> '';
    INSERT OR IGNORE INTO title_search_short (prefix, title_id)
        SELECT p, title_id FROM (
            SELECT boxset_search_prefix(term, 1) AS p, title_id FROM title_search_term
            WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id)
            UNION
            SELECT boxset_search_prefix(term, 2), title_id FROM title_search_term
            WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id)
        ) WHERE p <> '';
    INSERT INTO title_search_text (title_id, text)
        SELECT title_id, group_concat(term, char(1)) FROM
            (SELECT title_id, term FROM title_search_term
             WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id)
             ORDER BY title_id, term)
        GROUP BY title_id;
END;
-- +goose StatementEnd

INSERT OR IGNORE INTO title_search_term (title_id, term)
    SELECT t.id, boxset_search_normalize(t.name) FROM title t
    WHERE boxset_search_normalize(t.name) <> '';

INSERT OR IGNORE INTO title_search_term (title_id, term)
    SELECT ta.title_id, boxset_search_normalize(ta.alias)
    FROM title_alias ta
    WHERE (ta.generation_id IS NULL OR EXISTS
        (SELECT 1 FROM alias_generation g WHERE g.id = ta.generation_id AND g.state = 'active'))
      AND boxset_search_normalize(ta.alias) <> '';

INSERT OR IGNORE INTO title_search_short (prefix, title_id)
    SELECT p, title_id FROM (
        SELECT boxset_search_prefix(term, 1) AS p, title_id FROM title_search_term
        UNION
        SELECT boxset_search_prefix(term, 2), title_id FROM title_search_term
    ) WHERE p <> '';

INSERT INTO title_search_text (title_id, text)
    SELECT title_id, group_concat(term, char(1)) FROM
        (SELECT title_id, term FROM title_search_term ORDER BY title_id, term)
    GROUP BY title_id;

-- Retire the exact 00011 derived objects and their nine synchronization
-- triggers. Canonical rows and the other triggers are untouched.
DROP TRIGGER title_search_doc_ai;
DROP TRIGGER title_search_doc_ad;
DROP TRIGGER title_search_doc_title_ai;
DROP TRIGGER title_search_doc_title_ad;
DROP TRIGGER title_search_doc_title_au;
DROP TRIGGER title_search_doc_alias_ai;
DROP TRIGGER title_search_doc_alias_ad;
DROP TRIGGER title_search_doc_alias_au;
DROP TRIGGER title_search_doc_generation_au;
DROP TABLE title_search_doc;
DROP TABLE title_search_title;

CREATE TABLE library_search_migration (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    transition     TEXT NOT NULL,
    recipe         TEXT NOT NULL,
    source_titles  INTEGER NOT NULL CHECK (source_titles >= 0),
    source_aliases INTEGER NOT NULL CHECK (source_aliases >= 0),
    term_rows      INTEGER NOT NULL CHECK (term_rows >= 0),
    verified       INTEGER NOT NULL CHECK (verified IN (0, 1)),
    contracted     INTEGER NOT NULL CHECK (contracted IN (0, 1))
) STRICT;

INSERT INTO library_search_migration
    (id, transition, recipe, source_titles, source_aliases, term_rows, verified, contracted)
    SELECT 1, '21->22', 'browse.search.nfc-lower-nfc.1',
        (SELECT count(*) FROM title),
        (SELECT count(*) FROM title_alias WHERE generation_id IS NULL OR EXISTS
            (SELECT 1 FROM alias_generation g WHERE g.id = title_alias.generation_id AND g.state = 'active')),
        (SELECT count(*) FROM title_search_term),
        0, 1;
