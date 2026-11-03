-- +goose Up

DROP TRIGGER title_search_title_ai;
DROP TRIGGER title_search_title_ad;
DROP TRIGGER title_search_title_au;
DROP TRIGGER title_search_alias_ai;
DROP TRIGGER title_search_alias_ad;
DROP TRIGGER title_search_alias_au;
DROP TABLE title_search;
DROP VIEW search_term;

-- U+0001 cannot occur in a validated name or alias, so phrases cannot cross fields.
CREATE TABLE title_search_doc (
    title_id INTEGER PRIMARY KEY,
    term     TEXT NOT NULL
) STRICT;

CREATE VIRTUAL TABLE title_search_title USING fts5 (term, content = 'title_search_doc', content_rowid = 'title_id', tokenize = 'trigram');

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_ai AFTER INSERT ON title_search_doc
BEGIN
    INSERT INTO title_search_title (rowid, term) VALUES (NEW.title_id, NEW.term);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_ad AFTER DELETE ON title_search_doc
BEGIN
    INSERT INTO title_search_title (title_search_title, rowid, term) VALUES ('delete', OLD.title_id, OLD.term);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_title_ai AFTER INSERT ON title
BEGIN
    DELETE FROM title_search_doc WHERE title_id = NEW.id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_title_ad AFTER DELETE ON title
BEGIN
    DELETE FROM title_search_doc WHERE title_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_title_au AFTER UPDATE OF id, name ON title
BEGIN
    DELETE FROM title_search_doc WHERE title_id IN (OLD.id, NEW.id);
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_ai AFTER INSERT ON title_alias
WHEN NEW.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id = NEW.title_id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.title_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_ad AFTER DELETE ON title_alias
WHEN OLD.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id = OLD.title_id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = OLD.title_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_au AFTER UPDATE OF id, title_id, generation_id, alias ON title_alias
WHEN OLD.generation_id IS NULL OR NEW.generation_id IS NULL
    OR EXISTS (SELECT 1 FROM alias_generation WHERE id IN (OLD.generation_id, NEW.generation_id) AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE
        (title_id = OLD.title_id AND (OLD.generation_id IS NULL OR EXISTS
            (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')))
        OR (title_id = NEW.title_id AND (NEW.generation_id IS NULL OR EXISTS
            (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')));
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE
            (t.id = OLD.title_id AND (OLD.generation_id IS NULL OR EXISTS
                (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')))
            OR (t.id = NEW.title_id AND (NEW.generation_id IS NULL OR EXISTS
                (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')));
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_generation_au AFTER UPDATE OF state ON alias_generation
WHEN OLD.state <> NEW.state AND (OLD.state = 'active' OR NEW.state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
END;
-- +goose StatementEnd

INSERT INTO title_search_doc (title_id, term)
    SELECT t.id, t.name || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
        FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
            EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
    FROM title t ORDER BY t.id;

INSERT INTO title_search_title (title_search_title, rank) VALUES ('integrity-check', 1);
