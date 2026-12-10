-- +goose Up
-- Browse collation. A title page orders by a stored language-specific
-- collation key and then the canonical numeric id, so the order is the same on
-- every read and never a client locale or ASCII NOCASE. Keys are produced by
-- the installed x/text collator (`boxset_collation_key`) and kept in step with
-- title.name by triggers in the same transaction.
--
-- The supported contexts are the finite installed set this build declares:
-- en, de, es, fr, it, ja, ko, pt, ru, zh and the root und. A requested
-- language outside that set resolves to und, never an unbounded context row.

CREATE TABLE title_collation (
    title_id INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    language TEXT NOT NULL CHECK (length(language) BETWEEN 1 AND 64),
    sort_key BLOB NOT NULL,
    desc_key BLOB NOT NULL,
    name_missing INTEGER NOT NULL CHECK (name_missing IN (0, 1)),
    PRIMARY KEY (title_id, language)
) STRICT;

CREATE INDEX title_collation_page ON title_collation (language, name_missing, sort_key, title_id);
CREATE INDEX title_collation_page_desc ON title_collation (language, desc_key DESC, title_id DESC);

-- A title owns one key row per supported context. The key is over the current
-- name projection; an unavailable name keeps a deterministic key and a stored
-- missing flag, so it sorts after every named row without an expression sort.
INSERT INTO title_collation (title_id, language, sort_key, desc_key, name_missing)
SELECT t.id, l.language, boxset_collation_key(l.language, coalesce(t.name, '')),
    CAST((CASE WHEN t.name IS NULL THEN X'00' ELSE X'01' END) || boxset_collation_key(l.language, coalesce(t.name, '')) AS BLOB),
    CASE WHEN t.name IS NULL THEN 1 ELSE 0 END
FROM title t
CROSS JOIN (SELECT 'en' AS language UNION ALL SELECT 'de' UNION ALL SELECT 'es' UNION ALL SELECT 'fr' UNION ALL SELECT 'it' UNION ALL SELECT 'ja' UNION ALL SELECT 'ko' UNION ALL SELECT 'pt' UNION ALL SELECT 'ru' UNION ALL SELECT 'zh' UNION ALL SELECT 'und') l;

-- +goose StatementBegin
CREATE TRIGGER title_collation_ai AFTER INSERT ON title
BEGIN
    INSERT INTO title_collation (title_id, language, sort_key, desc_key, name_missing)
    SELECT NEW.id, l.language, boxset_collation_key(l.language, coalesce(NEW.name, '')),
        CAST((CASE WHEN NEW.name IS NULL THEN X'00' ELSE X'01' END) || boxset_collation_key(l.language, coalesce(NEW.name, '')) AS BLOB),
        CASE WHEN NEW.name IS NULL THEN 1 ELSE 0 END
    FROM (SELECT 'en' AS language UNION ALL SELECT 'de' UNION ALL SELECT 'es' UNION ALL SELECT 'fr' UNION ALL SELECT 'it' UNION ALL SELECT 'ja' UNION ALL SELECT 'ko' UNION ALL SELECT 'pt' UNION ALL SELECT 'ru' UNION ALL SELECT 'zh' UNION ALL SELECT 'und') l;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_collation_au AFTER UPDATE OF name ON title
BEGIN
    INSERT INTO title_collation (title_id, language, sort_key, desc_key, name_missing)
    SELECT NEW.id, l.language, boxset_collation_key(l.language, coalesce(NEW.name, '')),
        CAST((CASE WHEN NEW.name IS NULL THEN X'00' ELSE X'01' END) || boxset_collation_key(l.language, coalesce(NEW.name, '')) AS BLOB),
        CASE WHEN NEW.name IS NULL THEN 1 ELSE 0 END
    FROM (SELECT 'en' AS language UNION ALL SELECT 'de' UNION ALL SELECT 'es' UNION ALL SELECT 'fr' UNION ALL SELECT 'it' UNION ALL SELECT 'ja' UNION ALL SELECT 'ko' UNION ALL SELECT 'pt' UNION ALL SELECT 'ru' UNION ALL SELECT 'zh' UNION ALL SELECT 'und') l
    WHERE true
    ON CONFLICT (title_id, language) DO UPDATE
        SET sort_key = excluded.sort_key, desc_key = excluded.desc_key, name_missing = excluded.name_missing
        WHERE title_collation.sort_key <> excluded.sort_key
           OR title_collation.desc_key <> excluded.desc_key
           OR title_collation.name_missing <> excluded.name_missing;
END;
-- +goose StatementEnd
