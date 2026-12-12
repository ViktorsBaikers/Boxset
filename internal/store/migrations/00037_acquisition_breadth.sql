-- +goose Up
-- Acquisition breadth: eleven durable objects shared by feed delivery and
-- later queue consumers. Numbered 36 because 35 is the applied movie
-- backdrop migration in this tree; the contract named 35 before that landed.
-- Shortcut: representation only for non-feed objects, writers land with their
-- introducing slices; upgrade when each consumer ships.

CREATE TABLE feed_checkpoint (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    provider_key TEXT NOT NULL CHECK (length(provider_key) BETWEEN 1 AND 128),
    config_revision INTEGER NOT NULL CHECK (config_revision > 0),
    capability_revision INTEGER NOT NULL CHECK (capability_revision > 0),
    credential_binding_digest TEXT NOT NULL CHECK (length(credential_binding_digest) = 64 AND credential_binding_digest NOT GLOB '*[^0-9a-f]*'),
    representation_digest TEXT NOT NULL CHECK (length(representation_digest) = 64 AND representation_digest NOT GLOB '*[^0-9a-f]*'),
    marker_key_digest TEXT CHECK (marker_key_digest IS NULL OR (length(marker_key_digest) = 64 AND marker_key_digest NOT GLOB '*[^0-9a-f]*')),
    marker_published TEXT NOT NULL DEFAULT '' CHECK (json_valid(marker_published) OR marker_published = ''),
    state TEXT NOT NULL CHECK (state IN ('uninitialized','covered','gap','unavailable')),
    last_run_id INTEGER CHECK (last_run_id IS NULL OR last_run_id > 0),
    UNIQUE (provider_key, credential_binding_digest, representation_digest)
) STRICT;

CREATE TABLE feed_run (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    checkpoint_id INTEGER NOT NULL REFERENCES feed_checkpoint(id) ON DELETE RESTRICT,
    expected_checkpoint_revision INTEGER NOT NULL CHECK (expected_checkpoint_revision > 0),
    representation_digest TEXT NOT NULL CHECK (length(representation_digest) = 64),
    query_id INTEGER NOT NULL CHECK (query_id > 0),
    state TEXT NOT NULL CHECK (state IN ('reading','staged','covered','partial','unavailable','conflict')),
    page_count INTEGER NOT NULL CHECK (page_count BETWEEN 0 AND 4294967295),
    release_count INTEGER NOT NULL CHECK (release_count BETWEEN 0 AND 1000000),
    encoded_bytes INTEGER NOT NULL CHECK (encoded_bytes BETWEEN 0 AND 268435456),
    newest_key_digest TEXT,
    oldest_published TEXT NOT NULL DEFAULT '' CHECK (length(oldest_published) <= 65536),
    stop TEXT CHECK (stop IS NULL OR stop IN ('marker','source_terminal','initial_page','bound','outage','unknown_order','stale_revision')),
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 8192),
    UNIQUE (id, checkpoint_id)
) STRICT;

CREATE TABLE feed_delivery (
    run_id INTEGER NOT NULL REFERENCES feed_run(id) ON DELETE RESTRICT,
    release_id INTEGER NOT NULL CHECK (release_id > 0),
    consumer_kind TEXT NOT NULL CHECK (length(consumer_kind) BETWEEN 1 AND 128),
    consumer_namespace TEXT NOT NULL CHECK (length(consumer_namespace) BETWEEN 1 AND 128),
    consumer_id INTEGER NOT NULL CHECK (consumer_id > 0),
    consumer_revision INTEGER NOT NULL CHECK (consumer_revision > 0),
    target_set_id INTEGER NOT NULL CHECK (target_set_id > 0),
    target_set_revision INTEGER NOT NULL CHECK (target_set_revision > 0),
    target_digest TEXT NOT NULL CHECK (length(target_digest) = 64),
    revision INTEGER NOT NULL CHECK (revision > 0),
    state TEXT NOT NULL CHECK (state IN ('pending','accepted','reconciling','handled','rejected')),
    handling_namespace TEXT CHECK (handling_namespace IS NULL OR length(handling_namespace) BETWEEN 1 AND 128),
    handling_id INTEGER CHECK (handling_id IS NULL OR handling_id > 0),
    handling_revision INTEGER CHECK (handling_revision IS NULL OR handling_revision > 0),
    handled_at INTEGER CHECK (handled_at IS NULL OR handled_at >= 0),
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 8192),
    PRIMARY KEY (run_id, release_id, consumer_kind, consumer_namespace, consumer_id, consumer_revision),
    CHECK ((handling_namespace IS NULL) = (handling_id IS NULL) AND (handling_id IS NULL) = (handling_revision IS NULL)),
    CHECK (state <> 'handled' OR (handling_namespace IS NOT NULL AND handled_at IS NOT NULL))
) STRICT;

CREATE TABLE pending_release (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    title_id INTEGER NOT NULL REFERENCES title(id) ON DELETE RESTRICT,
    slot_id INTEGER NOT NULL REFERENCES slot(id) ON DELETE RESTRICT,
    target_set_id INTEGER NOT NULL CHECK (target_set_id > 0),
    target_set_revision INTEGER NOT NULL CHECK (target_set_revision > 0),
    provider_key TEXT NOT NULL CHECK (length(provider_key) BETWEEN 1 AND 128),
    release_id INTEGER NOT NULL CHECK (release_id > 0),
    capture_namespace TEXT NOT NULL CHECK (length(capture_namespace) BETWEEN 1 AND 128),
    capture_id INTEGER NOT NULL CHECK (capture_id > 0),
    capture_revision INTEGER NOT NULL CHECK (capture_revision > 0),
    release_key_digest TEXT NOT NULL CHECK (length(release_key_digest) = 64),
    scope_digest TEXT NOT NULL CHECK (length(scope_digest) = 64),
    first_added_at INTEGER NOT NULL CHECK (first_added_at >= 0),
    last_evaluated_at INTEGER NOT NULL CHECK (last_evaluated_at >= 0),
    reason TEXT NOT NULL CHECK (reason IN ('delay','client_unavailable','fallback')),
    state TEXT NOT NULL CHECK (state IN ('waiting','ready','held','dispatched','rejected','superseded')),
    decision_namespace TEXT NOT NULL CHECK (decision_namespace IN ('decision.pass','decision.file_evaluation')),
    decision_id INTEGER NOT NULL CHECK (decision_id > 0),
    decision_revision INTEGER NOT NULL CHECK (decision_revision > 0),
    config_revision INTEGER NOT NULL CHECK (config_revision > 0),
    delay_profile_revision INTEGER NOT NULL CHECK (delay_profile_revision > 0),
    blocker_observation_id INTEGER,
    blocker_observation_revision INTEGER,
    next_eligible_at INTEGER,
    next_check_at INTEGER,
    submission_intent_id INTEGER,
    why TEXT NOT NULL DEFAULT '' CHECK (length(why) <= 8192),
    UNIQUE (provider_key, release_key_digest, scope_digest),
    CHECK ((blocker_observation_id IS NULL) = (blocker_observation_revision IS NULL)),
    CHECK (state <> 'dispatched' OR submission_intent_id IS NOT NULL)
) STRICT;

CREATE TABLE client_dispatch_rotation (
    protocol TEXT PRIMARY KEY CHECK (protocol IN ('torrent','usenet')),
    revision INTEGER NOT NULL CHECK (revision > 0),
    last_client_key TEXT CHECK (last_client_key IS NULL OR length(last_client_key) BETWEEN 1 AND 128),
    accepted_submission_id INTEGER,
    accepted_item_id INTEGER,
    accepted_at INTEGER,
    CHECK ((last_client_key IS NULL AND accepted_submission_id IS NULL AND accepted_item_id IS NULL AND accepted_at IS NULL)
        OR (last_client_key IS NOT NULL AND accepted_submission_id IS NOT NULL AND accepted_at IS NOT NULL))
) STRICT;

CREATE TABLE acquisition_handling_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL CHECK (revision > 0),
    completed_handling INTEGER CHECK (completed_handling IS NULL OR completed_handling IN (0,1)),
    auto_redownload_failed INTEGER CHECK (auto_redownload_failed IS NULL OR auto_redownload_failed IN (0,1)),
    auto_redownload_interactive_failures INTEGER CHECK (auto_redownload_interactive_failures IS NULL OR auto_redownload_interactive_failures IN (0,1)),
    provenance_digest TEXT NOT NULL CHECK (length(provenance_digest) = 64),
    updated_at INTEGER NOT NULL CHECK (updated_at >= 0)
) STRICT;

CREATE TABLE client_cleanup_intent (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    removal_operation_id INTEGER,
    item_record_id INTEGER NOT NULL CHECK (item_record_id > 0),
    item_revision INTEGER NOT NULL CHECK (item_revision > 0),
    branch TEXT NOT NULL CHECK (branch IN ('completed','failed')),
    completion_id INTEGER,
    failure_history_id INTEGER,
    producer_digest TEXT NOT NULL CHECK (length(producer_digest) = 64),
    effect TEXT CHECK (effect IS NULL OR effect IN ('record_only','record_and_payload')),
    config_revision INTEGER NOT NULL CHECK (config_revision > 0),
    policy_state TEXT NOT NULL CHECK (policy_state IN ('configured','disabled','unconfigured')),
    policy_config_revision INTEGER,
    policy_revision INTEGER,
    policy_restore_epoch INTEGER,
    seeding_revision INTEGER,
    dependency_namespace TEXT,
    dependency_id INTEGER,
    dependency_revision INTEGER,
    dependency_digest TEXT,
    state TEXT NOT NULL CHECK (state IN ('disabled','unconfigured','waiting_eligibility','waiting_seed','pending','running','unknown','reconciling','complete','review')),
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 8192 AND json_valid(reason) OR length(reason) <= 8192),
    CHECK ((branch = 'completed' AND completion_id IS NOT NULL AND failure_history_id IS NULL) OR (branch = 'failed' AND failure_history_id IS NOT NULL AND completion_id IS NULL)),
    CHECK ((policy_config_revision IS NULL) = (policy_revision IS NULL) AND (policy_revision IS NULL) = (policy_restore_epoch IS NULL)),
    CHECK ((dependency_namespace IS NULL) = (dependency_id IS NULL) AND (dependency_id IS NULL) = (dependency_revision IS NULL) AND (dependency_revision IS NULL) = (dependency_digest IS NULL))
) STRICT;
CREATE UNIQUE INDEX client_cleanup_completion ON client_cleanup_intent(completion_id, item_record_id) WHERE completion_id IS NOT NULL;
CREATE UNIQUE INDEX client_cleanup_failure ON client_cleanup_intent(failure_history_id, item_record_id) WHERE failure_history_id IS NOT NULL;

CREATE TABLE client_recovery_attempt (
    operation_namespace TEXT NOT NULL CHECK (length(operation_namespace) BETWEEN 1 AND 128),
    operation_id INTEGER NOT NULL CHECK (operation_id > 0),
    blocker_kind TEXT NOT NULL CHECK (blocker_kind IN ('identity','selection','probe','root','permission','space','corrupt','incomplete','encrypted','unsupported','non_media')),
    evidence_revision INTEGER NOT NULL CHECK (evidence_revision > 0),
    environment_revision INTEGER NOT NULL CHECK (environment_revision > 0),
    ordinal INTEGER NOT NULL CHECK (ordinal BETWEEN 1 AND 3),
    revision INTEGER NOT NULL CHECK (revision > 0),
    state TEXT NOT NULL CHECK (state IN ('reserved','running','unknown','reconciled','succeeded','failed','review')),
    due_at INTEGER NOT NULL CHECK (due_at >= 0),
    reserved_at INTEGER NOT NULL CHECK (reserved_at >= 0),
    finished_at INTEGER,
    required_job_id INTEGER REFERENCES job(id) ON DELETE RESTRICT,
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 8192),
    preservation_kind TEXT NOT NULL DEFAULT 'live' CHECK (preservation_kind = 'live'),
    charge_installation_id INTEGER NOT NULL DEFAULT 0 CHECK (charge_installation_id >= 0),
    charge_source_kind TEXT,
    charge_source_file_sha256 TEXT,
    charge_source_prefix INTEGER,
    charge_source_schema_sha256 TEXT,
    charge_original_sha256 TEXT,
    charge_record TEXT,
    PRIMARY KEY (operation_namespace, operation_id, blocker_kind, evidence_revision, environment_revision, ordinal)
) STRICT;
CREATE UNIQUE INDEX client_recovery_unresolved ON client_recovery_attempt(operation_namespace, operation_id, blocker_kind, evidence_revision, environment_revision) WHERE state IN ('reserved','running','unknown');

CREATE TABLE client_hygiene_policy (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL CHECK (revision > 0),
    stalled_seconds INTEGER NOT NULL CHECK (stalled_seconds BETWEEN 1 AND 604800),
    slow_bytes_per_second INTEGER NOT NULL CHECK (slow_bytes_per_second >= 0),
    slow_seconds INTEGER NOT NULL CHECK (slow_seconds BETWEEN 1 AND 604800),
    metadata_seconds INTEGER NOT NULL CHECK (metadata_seconds BETWEEN 1 AND 604800),
    strikes INTEGER NOT NULL CHECK (strikes BETWEEN 1 AND 10),
    action TEXT NOT NULL CHECK (action IN ('notice','pause','remove_record','remove_payload','blocklist_research')),
    provenance_digest TEXT NOT NULL CHECK (length(provenance_digest) = 64),
    updated_at INTEGER NOT NULL CHECK (updated_at >= 0)
) STRICT;

CREATE TABLE client_hygiene_state (
    item_record_id INTEGER NOT NULL CHECK (item_record_id > 0),
    policy_revision INTEGER NOT NULL CHECK (policy_revision > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    condition TEXT NOT NULL CHECK (condition IN ('stalled','slow','metadata_stuck')),
    session_generation TEXT NOT NULL CHECK (length(session_generation) BETWEEN 1 AND 128),
    last_observation_id INTEGER NOT NULL CHECK (last_observation_id > 0),
    last_observation_revision INTEGER NOT NULL CHECK (last_observation_revision > 0),
    sequence_u64 TEXT NOT NULL CHECK (length(sequence_u64) BETWEEN 1 AND 20),
    first_evidenced_at INTEGER NOT NULL CHECK (first_evidenced_at >= 0),
    last_evidenced_at INTEGER NOT NULL CHECK (last_evidenced_at >= 0),
    strikes INTEGER NOT NULL CHECK (strikes BETWEEN 0 AND 10),
    state TEXT NOT NULL CHECK (state IN ('watching','notice','action_pending','unknown','reconciling','resolved','review')),
    causal_event_digest TEXT NOT NULL CHECK (length(causal_event_digest) = 64),
    handling_operation_namespace TEXT,
    handling_operation_id INTEGER,
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 8192),
    PRIMARY KEY (item_record_id, policy_revision, condition),
    UNIQUE (causal_event_digest, item_record_id, condition),
    CHECK ((handling_operation_namespace IS NULL) = (handling_operation_id IS NULL))
) STRICT;

CREATE TABLE search_schedule_occurrence (
    schedule_id INTEGER NOT NULL REFERENCES schedule(id) ON DELETE RESTRICT,
    schedule_revision INTEGER NOT NULL CHECK (schedule_revision > 0),
    due_at INTEGER NOT NULL CHECK (due_at >= 0),
    zone TEXT NOT NULL CHECK (length(zone) BETWEEN 1 AND 128),
    scope_digest TEXT NOT NULL CHECK (length(scope_digest) = 64),
    search_id INTEGER NOT NULL CHECK (search_id > 0),
    state TEXT NOT NULL CHECK (state IN ('accepted','paused','complete','exhausted')),
    revision INTEGER NOT NULL CHECK (revision > 0),
    PRIMARY KEY (schedule_id, schedule_revision, due_at),
    UNIQUE (search_id)
) STRICT;

CREATE INDEX feed_run_resume ON feed_run(state, id);
CREATE INDEX feed_run_checkpoint ON feed_run(checkpoint_id, id);
CREATE INDEX feed_delivery_pending ON feed_delivery(consumer_namespace, state, run_id, release_id, consumer_id, consumer_revision);
CREATE INDEX pending_release_due ON pending_release(state, next_check_at, id);
CREATE INDEX pending_release_slot ON pending_release(slot_id, state, id);
CREATE INDEX pending_release_intent ON pending_release(submission_intent_id, id) WHERE submission_intent_id IS NOT NULL;
CREATE INDEX cleanup_reconcile ON client_cleanup_intent(state, id);
CREATE INDEX cleanup_item ON client_cleanup_intent(item_record_id, id);
CREATE INDEX recovery_due ON client_recovery_attempt(state, due_at, operation_namespace, operation_id, ordinal);
CREATE INDEX hygiene_state_action ON client_hygiene_state(state, item_record_id);
CREATE INDEX schedule_occurrence_search ON search_schedule_occurrence(search_id);

-- +goose Down
-- Forward-only: no down migration.
