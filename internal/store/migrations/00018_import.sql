-- +goose Up
-- Publication: the movie management policy/membership/action rows the applied
-- 00013 baseline left unshipped, the target/fence group every rooted writer
-- joins, the root/bin/operation/step/receipt rows one placement owns, the
-- Library publication link and the one movie naming configuration.

-- Movie management policy and membership. AddedAt is immutable creation
-- evidence; no update path rewrites it.
CREATE TABLE movie_policy (
    title_id              INTEGER PRIMARY KEY REFERENCES title (id) ON DELETE CASCADE,
    profile               TEXT NOT NULL CHECK (length(profile) BETWEEN 1 AND 64),
    monitored             INTEGER NOT NULL CHECK (monitored IN (0, 1)),
    minimum_availability  TEXT NOT NULL CHECK (minimum_availability IN ('announced', 'in_cinemas', 'released')),
    root_id               TEXT CHECK (root_id IS NULL OR length(root_id) BETWEEN 1 AND 128),
    root_revision         INTEGER CHECK (root_revision IS NULL OR root_revision > 0),
    naming_revision       INTEGER NOT NULL DEFAULT 1 CHECK (naming_revision > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    created_at            INTEGER NOT NULL
) STRICT;

CREATE TABLE movie_membership (
    library_id INTEGER NOT NULL REFERENCES library (id) ON DELETE RESTRICT,
    title_id   INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    added_at   INTEGER NOT NULL,
    PRIMARY KEY (library_id, title_id)
) STRICT;

CREATE INDEX movie_membership_added ON movie_membership (library_id, added_at, title_id);

-- One durable movie action/replay row. The payload digest binds the request; an
-- exact replay returns the retained result even after the resource advanced.
CREATE TABLE library_movie_action (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    installation_id  TEXT NOT NULL CHECK (length(installation_id) = 12 AND installation_id NOT GLOB '*[^0-9a-f]*'),
    subject_kind     TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass', 'credential')),
    subject_id       INTEGER,
    operation_kind   TEXT NOT NULL CHECK (length(operation_kind) BETWEEN 1 AND 64),
    request_id       TEXT NOT NULL CHECK (length(request_id) = 32 AND request_id NOT GLOB '*[^0-9a-f]*'),
    payload_digest   TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    title_id         INTEGER REFERENCES title (id) ON DELETE RESTRICT,
    slot_id          INTEGER,
    revision         INTEGER NOT NULL CHECK (revision > 0),
    state            TEXT NOT NULL CHECK (state IN ('prepared', 'pending', 'complete', 'failed', 'reconciling')),
    result_kind      TEXT CHECK (result_kind IS NULL OR length(result_kind) BETWEEN 1 AND 64),
    result_body      TEXT CHECK (result_body IS NULL OR (json_valid(result_body) AND length(CAST(result_body AS BLOB)) <= 1048576)),
    result_revision  INTEGER CHECK (result_revision IS NULL OR result_revision > 0),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    CHECK ((subject_kind = 'user' AND subject_id > 0)
        OR (subject_kind IN ('local_bypass', 'credential') AND subject_id IS NULL)),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id),
    UNIQUE (installation_id, operation_kind, request_id)
) STRICT;

-- Revisioned target and fence sets. Inactive sets accept members; sealing
-- freezes the ordinal sequence, digest and relationships.
CREATE TABLE library_target_set (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    revision      INTEGER NOT NULL CHECK (revision > 0),
    count         INTEGER NOT NULL CHECK (count BETWEEN 0 AND 1000000),
    encoded_bytes INTEGER NOT NULL CHECK (encoded_bytes BETWEEN 0 AND 268435456),
    sha256        TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    state         TEXT NOT NULL CHECK (state IN ('inactive', 'sealed')),
    UNIQUE (id, revision)
) STRICT;

CREATE TABLE library_target (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    target_set_id      INTEGER NOT NULL,
    target_set_revision INTEGER NOT NULL,
    ordinal            INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    title_id           INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    slot_id            INTEGER NOT NULL,
    episode_id         INTEGER,
    required_part_id   INTEGER,
    FOREIGN KEY (target_set_id, target_set_revision) REFERENCES library_target_set (id, revision) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT,
    UNIQUE (target_set_id, target_set_revision, ordinal),
    UNIQUE (id, target_set_id, target_set_revision),
    CHECK ((episode_id IS NULL) = (required_part_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX library_target_movie ON library_target (target_set_id, target_set_revision, title_id)
    WHERE episode_id IS NULL;

CREATE TABLE library_target_fence (
    target_id          INTEGER NOT NULL,
    target_set_id      INTEGER NOT NULL,
    target_set_revision INTEGER NOT NULL,
    fence_set_id       INTEGER NOT NULL,
    fence_set_revision INTEGER NOT NULL,
    PRIMARY KEY (target_id, fence_set_id),
    FOREIGN KEY (target_id, target_set_id, target_set_revision) REFERENCES library_target (id, target_set_id, target_set_revision) ON DELETE RESTRICT
) STRICT;

CREATE TABLE library_fence_set (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    revision      INTEGER NOT NULL CHECK (revision > 0),
    count         INTEGER NOT NULL CHECK (count BETWEEN 0 AND 64000000),
    encoded_bytes INTEGER NOT NULL CHECK (encoded_bytes BETWEEN 0 AND 268435456),
    sha256        TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    state         TEXT NOT NULL CHECK (state IN ('inactive', 'sealed')),
    UNIQUE (id, revision)
) STRICT;

CREATE TABLE library_fence_entry (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    fence_set_id       INTEGER NOT NULL,
    fence_set_revision INTEGER NOT NULL,
    ordinal            INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 63999999),
    resource_kind      TEXT NOT NULL CHECK (resource_kind IN ('title','slot','membership_set','slot_policy','profile','ownership','selection','root','numbering','mapping','needs_set','keeps_set','satisfaction_set','retirement','file','metadata','restrictions','path_mapping','naming','dependency_set','library_configuration')),
    local_id           INTEGER,
    token_id           TEXT,
    expected_revision  INTEGER NOT NULL CHECK (expected_revision > 0),
    FOREIGN KEY (fence_set_id, fence_set_revision) REFERENCES library_fence_set (id, revision) ON DELETE RESTRICT,
    UNIQUE (fence_set_id, fence_set_revision, ordinal),
    UNIQUE (id, fence_set_id, fence_set_revision),
    CHECK ((resource_kind IN ('root', 'path_mapping') AND local_id IS NULL AND token_id IS NOT NULL AND length(token_id) BETWEEN 1 AND 128)
        OR (resource_kind NOT IN ('root', 'path_mapping') AND local_id IS NOT NULL AND local_id > 0 AND token_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX library_fence_entry_local ON library_fence_entry (fence_set_id, fence_set_revision, resource_kind, local_id)
    WHERE local_id IS NOT NULL;
CREATE UNIQUE INDEX library_fence_entry_token ON library_fence_entry (fence_set_id, fence_set_revision, resource_kind, token_id)
    WHERE token_id IS NOT NULL;

CREATE TABLE library_effect_fence (
    fence_entry_id     INTEGER NOT NULL REFERENCES library_fence_entry (id) ON DELETE RESTRICT,
    operation_namespace TEXT NOT NULL CHECK (length(operation_namespace) BETWEEN 1 AND 64),
    operation_id       INTEGER NOT NULL CHECK (operation_id > 0),
    step_id            INTEGER NOT NULL CHECK (step_id > 0),
    state              TEXT NOT NULL CHECK (state IN ('accepted', 'unknown')),
    PRIMARY KEY (fence_entry_id, operation_namespace, operation_id, step_id)
) STRICT;

CREATE INDEX library_effect_fence_active ON library_effect_fence (state, fence_entry_id);

-- The configured root registry and its observations.
CREATE TABLE fileplace_root (
    id         TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
    path       TEXT NOT NULL CHECK (length(path) BETWEEN 1 AND 4096),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    state      TEXT NOT NULL CHECK (state IN ('available', 'unavailable', 'changed')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE fileplace_root_observation (
    root_id       TEXT NOT NULL REFERENCES fileplace_root (id) ON DELETE RESTRICT,
    revision      INTEGER NOT NULL CHECK (revision > 0),
    observed_at   INTEGER NOT NULL,
    state         TEXT NOT NULL,
    case_semantics TEXT NOT NULL CHECK (case_semantics IN ('sensitive', 'insensitive', 'unknown')),
    normalization TEXT NOT NULL CHECK (normalization IN ('none', 'nfc', 'nfd', 'unknown')),
    hardlink      TEXT NOT NULL CHECK (hardlink IN ('supported', 'unsupported', 'unknown')),
    bin_rename    TEXT NOT NULL CHECK (bin_rename IN ('same_filesystem', 'cross_filesystem', 'unsupported', 'unknown')),
    inode_stable  INTEGER NOT NULL CHECK (inode_stable IN (0, 1)),
    free_bytes    INTEGER NOT NULL CHECK (free_bytes >= 0),
    writable      INTEGER NOT NULL CHECK (writable IN (0, 1)),
    evidence      TEXT NOT NULL DEFAULT '' CHECK (length(CAST(evidence AS BLOB)) <= 8192),
    PRIMARY KEY (root_id, revision)
) STRICT;

CREATE TABLE fileplace_local_source (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    incarnation TEXT NOT NULL CHECK (length(incarnation) BETWEEN 1 AND 64),
    root_id    TEXT NOT NULL REFERENCES fileplace_root (id) ON DELETE RESTRICT,
    root_revision INTEGER NOT NULL CHECK (root_revision > 0),
    manifest_sha256 TEXT NOT NULL CHECK (length(manifest_sha256) = 64),
    state      TEXT NOT NULL CHECK (state IN ('pending', 'admitted', 'failed', 'reconciling')),
    created_at INTEGER NOT NULL,
    UNIQUE (id, revision)
) STRICT;

CREATE TABLE fileplace_local_file (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    source_id  INTEGER NOT NULL,
    source_revision INTEGER NOT NULL CHECK (source_revision > 0),
    file_id    INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    relative_path TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 1024),
    size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
    sha256     TEXT CHECK (sha256 IS NULL OR length(sha256) = 64),
    descriptor_sha256 TEXT NOT NULL CHECK (length(descriptor_sha256) = 64),
    FOREIGN KEY (source_id, source_revision) REFERENCES fileplace_local_source (id, revision) ON DELETE RESTRICT,
    UNIQUE (id, source_id, source_revision)
) STRICT;

-- One durable physical operation. Revision is the operation CAS token; the
-- state is the physical phase.
CREATE TABLE fileplace_file_operation (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    work_kind        TEXT NOT NULL CHECK (work_kind IN ('import', 'rename', 'restore')),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'reconciling', 'committed', 'blocked', 'cancelled')),
    authority_id     INTEGER NOT NULL CHECK (authority_id >= 0),
    source_root      TEXT NOT NULL,
    source_path      TEXT NOT NULL CHECK (length(source_path) BETWEEN 1 AND 1024),
    destination_root TEXT NOT NULL,
    destination_path TEXT NOT NULL CHECK (length(destination_path) BETWEEN 1 AND 1024),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

-- One accepted physical step. A step's own row is its accepted ancestry; the
-- operation result never substitutes for it.
CREATE TABLE fileplace_effect_step (
    id                INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id      INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    ordinal           INTEGER NOT NULL CHECK (ordinal > 0),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    kind              TEXT NOT NULL CHECK (kind IN ('stage', 'preserve', 'publish', 'rename', 'unlink_preserved_source', 'restore', 'purge', 'client_remove')),
    state             TEXT NOT NULL CHECK (state IN ('prepared', 'accepted', 'applied', 'not_applied', 'unknown')),
    authority_id      INTEGER NOT NULL CHECK (authority_id >= 0),
    source_root       TEXT,
    source_path       TEXT CHECK (source_path IS NULL OR length(source_path) BETWEEN 1 AND 1024),
    destination_root  TEXT,
    destination_path  TEXT CHECK (destination_path IS NULL OR length(destination_path) BETWEEN 1 AND 1024),
    input_sha256      TEXT NOT NULL CHECK (length(input_sha256) = 64),
    result_sha256     TEXT CHECK (result_sha256 IS NULL OR length(result_sha256) = 64),
    reason            TEXT CHECK (reason IS NULL OR length(reason) <= 4096),
    accepted_at       INTEGER,
    observed_at       INTEGER,
    UNIQUE (operation_id, ordinal)
) STRICT;

CREATE TABLE fileplace_bin_entry (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    root_id         TEXT NOT NULL REFERENCES fileplace_root (id) ON DELETE RESTRICT,
    relative_path   TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 1024),
    original_path   TEXT NOT NULL CHECK (length(original_path) BETWEEN 1 AND 1024),
    file_id         INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    slot_id         INTEGER REFERENCES slot (id) ON DELETE RESTRICT,
    size_bytes      INTEGER NOT NULL CHECK (size_bytes >= 0),
    sha256          TEXT NOT NULL CHECK (length(sha256) = 64),
    origin          TEXT NOT NULL CHECK (origin IN ('preserved', 'adopted')),
    preserved_at    INTEGER NOT NULL,
    adopted_at      INTEGER,
    state           TEXT NOT NULL CHECK (state IN ('present', 'adopted', 'purged')),
    UNIQUE (id, revision)
) STRICT;

CREATE TABLE fileplace_bin_receipt (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    bin_entry_id INTEGER NOT NULL REFERENCES fileplace_bin_entry (id) ON DELETE RESTRICT,
    operation_id INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    sha256       TEXT NOT NULL CHECK (length(sha256) = 64),
    created_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE fileplace_publication_receipt (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id     INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    work_kind        TEXT NOT NULL CHECK (work_kind IN ('import', 'rename', 'restore')),
    file_id          INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    source_root      TEXT NOT NULL,
    source_path      TEXT NOT NULL CHECK (length(source_path) BETWEEN 1 AND 1024),
    destination_root TEXT NOT NULL,
    destination_path TEXT NOT NULL CHECK (length(destination_path) BETWEEN 1 AND 1024),
    transfer_mode    TEXT NOT NULL CHECK (transfer_mode IN ('hardlink', 'copy', 'rename', 'already_in_place', 'unknown')),
    bytes_read       INTEGER NOT NULL CHECK (bytes_read >= 0),
    bytes_written    INTEGER NOT NULL CHECK (bytes_written >= 0),
    source_sha256    TEXT CHECK (source_sha256 IS NULL OR length(source_sha256) = 64),
    destination_sha256 TEXT CHECK (destination_sha256 IS NULL OR length(destination_sha256) = 64),
    sha256           TEXT CHECK (sha256 IS NULL OR length(sha256) = 64),
    state            TEXT NOT NULL CHECK (state IN ('verified', 'unknown')),
    verified_at      INTEGER NOT NULL,
    committed_at     INTEGER NOT NULL
) STRICT;

CREATE TABLE fileplace_publication_preservation (
    receipt_id   INTEGER NOT NULL REFERENCES fileplace_publication_receipt (id) ON DELETE RESTRICT,
    bin_receipt_id INTEGER NOT NULL REFERENCES fileplace_bin_receipt (id) ON DELETE RESTRICT,
    PRIMARY KEY (receipt_id, bin_receipt_id)
) STRICT;

CREATE TABLE library_publication_link (
    receipt_id     INTEGER PRIMARY KEY REFERENCES fileplace_publication_receipt (id) ON DELETE RESTRICT,
    operation_id   INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    file_id        INTEGER NOT NULL REFERENCES file (id) ON DELETE RESTRICT,
    selection_id   INTEGER,
    selection_revision INTEGER,
    selected_file_id INTEGER,
    evidence_sha256 TEXT NOT NULL CHECK (length(evidence_sha256) = 64),
    committed_at   INTEGER NOT NULL,
    CHECK ((selection_id IS NULL) = (selected_file_id IS NULL)),
    CHECK ((selection_id IS NULL) = (selection_revision IS NULL))
) STRICT;

-- The one movie naming configuration. Seeded once; a restart and restore keep
-- the stored revision and values.
CREATE TABLE file_naming_config (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    revision     INTEGER NOT NULL CHECK (revision > 0),
    movie_rename INTEGER NOT NULL CHECK (movie_rename IN (0, 1)),
    movie_file   TEXT NOT NULL CHECK (length(CAST(movie_file AS BLOB)) BETWEEN 1 AND 4096),
    movie_folder TEXT NOT NULL CHECK (length(CAST(movie_folder AS BLOB)) BETWEEN 1 AND 4096)
) STRICT;

INSERT INTO file_naming_config (id, revision, movie_rename, movie_file, movie_folder)
VALUES (1, 1, 0, '{Movie Title} ({Release Year}) {Quality Full}', '{Movie Title} ({Release Year})');

-- +goose Down
DROP TABLE file_naming_config;
DROP TABLE library_publication_link;
DROP TABLE fileplace_publication_preservation;
DROP TABLE fileplace_publication_receipt;
DROP TABLE fileplace_bin_receipt;
DROP TABLE fileplace_bin_entry;
DROP TABLE fileplace_effect_step;
DROP TABLE fileplace_file_operation;
DROP TABLE fileplace_local_file;
DROP TABLE fileplace_local_source;
DROP TABLE fileplace_root_observation;
DROP TABLE fileplace_root;
DROP TABLE library_effect_fence;
DROP TABLE library_fence_entry;
DROP TABLE library_fence_set;
DROP TABLE library_target_fence;
DROP TABLE library_target;
DROP TABLE library_target_set;
DROP TABLE library_movie_action;
DROP TABLE movie_membership;
DROP TABLE movie_policy;
