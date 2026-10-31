-- +goose Up
-- A media title page is ordered by id or by (kind, id): one composite index
-- serves the kind sort and its keyset seek. Id order is the rowid itself, so no
-- second index is added. The media-list revision moves with the rows a list
-- returns, in the transaction that changes them, so a page's change hint and
-- its rows come from one snapshot.

CREATE INDEX title_kind_page ON title (kind, id);

INSERT INTO collection_revision (name, revision) VALUES ('media-list', 1);

-- A title's row is its identity, kind and name. A progress-only slot change
-- writes no title row and so leaves the revision alone.
-- +goose StatementBegin
CREATE TRIGGER title_media_list_insert AFTER INSERT ON title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_media_list_update AFTER UPDATE OF id, kind, name ON title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_media_list_delete AFTER DELETE ON title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd

-- Membership decides which titles a library filter returns.
-- +goose StatementBegin
CREATE TRIGGER library_title_media_list_insert AFTER INSERT ON library_title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_title_media_list_update AFTER UPDATE OF library_id, title_id ON library_title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_title_media_list_delete AFTER DELETE ON library_title BEGIN
    UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list';
END;
-- +goose StatementEnd
