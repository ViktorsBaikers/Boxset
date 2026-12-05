-- +goose Up
-- Canonical quality profiles, credential revisions and the installation's current
-- authorization configuration. Every row here is an owner fact: the profile
-- rows are the editable policy, the credential revisions identify one stored
-- credential's current version, and auth_current_config names the one reconciled
-- Server configuration.

CREATE TABLE profile (
    id            INTEGER PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 128),
    cutoff        TEXT NOT NULL CHECK (length(cutoff) BETWEEN 1 AND 64),
    size_min_mib  INTEGER NOT NULL CHECK (size_min_mib >= 0),
    size_max_mib  INTEGER CHECK (size_max_mib IS NULL OR size_max_mib >= size_min_mib),
    revision      INTEGER NOT NULL DEFAULT 1 CHECK (revision BETWEEN 1 AND 9223372036854775807),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE profile_quality (
    profile_id          INTEGER NOT NULL REFERENCES profile(id) ON DELETE CASCADE,
    position            INTEGER NOT NULL CHECK (position BETWEEN 1 AND 500),
    quality             TEXT NOT NULL CHECK (length(quality) BETWEEN 1 AND 64),
    allowed             INTEGER NOT NULL DEFAULT 1 CHECK (allowed IN (0, 1)),
    custom_format_score INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (profile_id, position),
    UNIQUE (profile_id, quality)
) STRICT;

INSERT INTO profile (id, name, cutoff, size_min_mib, size_max_mib, revision, created_at, updated_at) VALUES
    (1, 'any', 'bluray-720p', 0, NULL, 1, 0, 0),
    (2, 'HD-1080p', 'bluray-1080p', 500, 20000, 1, 0, 0),
    (3, 'HD-720p/SD', 'bluray-720p', 200, 8000, 1, 0, 0);

WITH quality (position, quality) AS (VALUES
    (1, 'sdtv'),
    (2, 'dvd'),
    (3, 'web-rip-480p'),
    (4, 'web-dl-480p'),
    (5, 'bluray-480p'),
    (6, 'hdtv-720p'),
    (7, 'web-rip-720p'),
    (8, 'web-dl-720p'),
    (9, 'bluray-720p'),
    (10, 'hdtv-1080p'),
    (11, 'web-rip-1080p'),
    (12, 'web-dl-1080p'),
    (13, 'bluray-1080p'),
    (14, 'remux-1080p'),
    (15, 'hdtv-2160p'),
    (16, 'web-rip-2160p'),
    (17, 'web-dl-2160p'),
    (18, 'bluray-2160p'),
    (19, 'remux-2160p')
)
INSERT INTO profile_quality (profile_id, position, quality, allowed, custom_format_score)
SELECT p.id, q.position, q.quality,
       CASE
           WHEN p.id = 1 THEN 1
           WHEN p.id = 2 AND q.position >= 10 THEN 1
           WHEN p.id = 3 AND q.position <= 9 THEN 1
           ELSE 0
       END,
       0
FROM profile p CROSS JOIN quality q;

-- The stored credential's own revision, kept apart from the account revision on
-- user. Existing rows start at the one legitimate initial version.
ALTER TABLE session ADD COLUMN revision INTEGER NOT NULL DEFAULT 1
    CHECK (revision BETWEEN 1 AND 9223372036854775807);

-- api_key's scope CHECK gains the fourth key kind. SQLite cannot widen a CHECK,
-- so the table is rebuilt with every keyed row and its verifier, user link, scope,
-- epoch and activity times preserved.
CREATE TABLE api_key_new (
    id           INTEGER PRIMARY KEY,
    token_sha256 TEXT NOT NULL UNIQUE CHECK (length(token_sha256) = 64 AND token_sha256 NOT GLOB '*[^0-9a-f]*'),
    user_id      INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    scope        TEXT NOT NULL CHECK (scope IN ('read', 'write', 'indexer-admin', 'admin')),
    epoch        INTEGER NOT NULL CHECK (epoch >= 1),
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL DEFAULT 0,
    revision     INTEGER NOT NULL DEFAULT 1 CHECK (revision BETWEEN 1 AND 9223372036854775807)
) STRICT;

INSERT INTO api_key_new (id, token_sha256, user_id, name, scope, epoch, created_at, last_used_at, revision)
SELECT id, token_sha256, user_id, name, scope, epoch, created_at, last_used_at, 1 FROM api_key;

DROP TABLE api_key;
ALTER TABLE api_key_new RENAME TO api_key;

-- The one reconciled Server configuration. It has no placeholder row: the first
-- validated startup inserts it, and a restart with equal configuration preserves
-- every revision. Digests are private implementation facts, never wire identity.
CREATE TABLE auth_current_config (
    id                      INTEGER PRIMARY KEY CHECK (id = 1),
    permission_revision     INTEGER NOT NULL CHECK (permission_revision BETWEEN 1 AND 9223372036854775807),
    identity_config_revision INTEGER NOT NULL CHECK (identity_config_revision BETWEEN 1 AND 9223372036854775807),
    bypass_revision         INTEGER NOT NULL CHECK (bypass_revision BETWEEN 1 AND 9223372036854775807),
    validated_config_digest TEXT NOT NULL CHECK (length(validated_config_digest) = 64 AND validated_config_digest NOT GLOB '*[^0-9a-f]*'),
    permission_config_digest TEXT NOT NULL CHECK (length(permission_config_digest) = 64 AND permission_config_digest NOT GLOB '*[^0-9a-f]*'),
    identity_config_digest  TEXT NOT NULL CHECK (length(identity_config_digest) = 64 AND identity_config_digest NOT GLOB '*[^0-9a-f]*'),
    bypass_config_digest    TEXT NOT NULL CHECK (length(bypass_config_digest) = 64 AND bypass_config_digest NOT GLOB '*[^0-9a-f]*')
) STRICT;
