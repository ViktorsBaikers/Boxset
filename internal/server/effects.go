package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Effects is what one started installation composes: the one store, the one
// jobs runtime and the owners that serve work from it. Every field that has
// landed is built here, never left nil for a later slice to fill in.
type Effects struct {
	DB       *store.DB
	Jobs     *jobs.Runtime
	Outbound *outbound.Client
	Library  *library.Library
	Metadata *metadata.Client
	Setup    *auth.Setup
	Sessions *auth.Sessions
	Keys     *auth.Keys
	Hub      *events.Hub
	Indexer  *indexer.Source
	Posters  *media.PosterCache
	Artwork  *media.Publisher
	Refresh  *media.RefreshService
	Grab     *grab.Service
	Spool    *grab.Spool
	Clients  *client.ConfigService
	Secrets  *secret.Store
	Drivers  *clientDrivers
	Queue    *queue.Machine
	Roots    *fileplace.Registry
	Placer   *fileplace.Placer
	Identify *identify.Importer
	Log      *slog.Logger
	Files    *files.Service
	Interop  *interop.Service
	Decision *decision.Engine
	Metrics  *metricRegistry
}

// NewEffects builds the composition around an open store and the installation's
// one setup owner. It starts nothing: the jobs runtime begins in the parent's
// ready transition, so no effect is dispatched before the installation is ready.
func NewEffects(db *store.DB, setup *auth.Setup, cfg ServeConfig, log *slog.Logger, current auth.CurrentAuthority) (*Effects, error) {
	if db == nil || setup == nil {
		return nil, errors.New("server: effects without a store")
	}
	if cfg.DataDir == "" {
		return nil, errors.New("server: effects without a data directory")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	// recheck is the one use-time authority check every mutating owner runs
	// inside its own write transaction, after any competing writer committed.
	recheck := func(right string) func(context.Context, *sql.Tx) error {
		return func(ctx context.Context, tx *sql.Tx) error {
			actor, ok := auth.ActorFrom(ctx)
			if !ok {
				return auth.ErrSessionInvalid
			}
			_, err := actor.Recheck(ctx, storedb.New(tx), right, now().UTC(), current)
			return err
		}
	}
	lib := library.New(db)
	lib.Authorize = recheck(auth.RightLibraryManage)
	// The hub is built after the runtime, because a frame id names the start the
	// runtime runs under; a transition can only be published once the runtime
	// started, which is after this assignment.
	var hub *events.Hub
	// The landed publish closure selects the hub declared here, so the default
	// is chosen here and not in ServeConfig.defaults(), where the hub is out of
	// scope. A caller that supplies its own Publish replaces it.
	// The bounded metrics registry: every post-commit job transition and
	// hub resync feeds it here, beside (never instead of) the hub publish a
	// caller-supplied Publish replaces. The backup class lookup reads the
	// finished row's durable params at publish time.
	metrics := newMetricRegistry()
	metrics.backupClass = backupClassLookup(db)
	basePublish := cfg.Publish
	if basePublish == nil {
		basePublish = func(ev jobs.Event) {
			// Household-private transitions never enter the generic
			// broadcast: the frame is suppressed before api.JobEvent
			// encoding, so no request identity, note or reason params
			// reach any stream. Generic system frames are unchanged.
			if requests.ClassifyWork(ev.Kind, ev.Params).Marked {
				return
			}
			if hub != nil {
				hub.Publish(events.Event{Name: events.NameJob, Payload: api.JobEvent(ev)})
			}
		}
	}
	publish := func(ev jobs.Event) {
		metrics.jobTransition(ev)
		basePublish(ev)
	}
	var engine *decision.Engine
	parser, err := parse.NewParser(parse.Options{Now: cfg.Now, Location: time.UTC})
	if err != nil {
		return nil, err
	}
	engine = decision.NewEngine(parser, cfg.Now)
	var source *indexer.Source
	var provider *metadata.Client
	var posters *media.PosterCache
	var artwork *media.Publisher
	machine := queue.NewMachine(db)
	machine.Now = now
	var configuredDrivers *clientDrivers
	// startImport is set once the roots, placer and library are composed; the
	// runtime starts after NewEffects returns, so no poll sees it unset.
	var startImport func(context.Context, string) (identify.ImportReport, error)
	runtime, err := jobs.New(db, jobs.Config{
		Now:     cfg.Now,
		After:   cfg.After,
		Boot:    cfg.Boot,
		Publish: publish,
		// The composition binds the runtime's failure records to the
		// installation's redacting logger, so a refused claim, sweep, transition
		// or reconciliation is one reason-coded line and never silence.
		Log: func(reason string, kv ...any) {
			if log == nil {
				return
			}
			log.Warn("job runtime", append([]any{"reason", reason}, kv...)...)
		},
		Zone: installZone(log),
	}, []jobs.Handler{jobs.PurgeHandler(lib), jobs.PruneHandler(db), rssHandler(func() *indexer.Source { return source }, db, engine, parser),
		pollHandler(machine, func() grab.DriverSource { return configuredDrivers }, db, log, func(ctx context.Context, clientID string) error {
			if startImport == nil {
				return nil
			}
			_, err := startImport(ctx, clientID)
			return err
		}), queue.ResearchHandler(machine), queue.CleanupHandler(machine, func() queue.CleanupDriverSource { return configuredDrivers }), metadataRefreshHandler(func() movieRefreshClient {
			if provider == nil {
				return nil
			}
			return provider
		}, func() *media.PosterCache { return posters }, db, now), backupCreateHandler(db, cfg.DataDir), backupTestHandler(db, cfg.DataDir), recoveryScopeHandler(db)})
	if err != nil {
		return nil, err
	}
	// The one outbound client this installation has: the runtime's own background
	// slot is its slot, so a physical send spends the same ceiling the attempts do,
	// and the composition's clock is its clock, so a budget wait is the one the
	// runtime already measures.
	httpClient := outbound.New(outbound.Config{
		Resolver:       cfg.Outbound.Resolver,
		Slot:           runtime.Slot,
		Now:            cfg.Now,
		After:          cfg.After,
		Version:        cfg.Version,
		Transport:      cfg.Outbound.Transport,
		ForbiddenHosts: cfg.Outbound.ForbiddenHosts,
		Budget:         budgetStore{db: db},
	})
	if err := httpClient.RestoreBudget(context.Background()); err != nil {
		return nil, err
	}
	secrets := secret.New(db, cfg.DataDir)
	interopSvc := &interop.Service{
		DB: db, Secrets: secrets, HTTP: httpClient,
		Forbidden: cfg.Outbound.ForbiddenHosts,
		Authorize: func(ctx context.Context, tx *sql.Tx, right string) error {
			return recheck(right)(ctx, tx)
		},
		Now: now,
	}
	source = indexer.New(db, httpClient, secrets, indexer.Config{
		Now: cfg.Now, Log: log, Authorize: recheck(auth.RightProvidersManage),
	})
	machine.Search = indexerSearch(source)
	machine.Failure = queue.FailurePolicy{ReSearch: true}
	configs := client.NewConfigService(db, secrets)
	drivers := &clientDrivers{
		configs: configs, http: httpClient, cfg: outbound.Config{
			Resolver: cfg.Outbound.Resolver, Slot: runtime.Slot, Now: cfg.Now, After: cfg.After,
			Version: cfg.Version, ForbiddenHosts: cfg.Outbound.ForbiddenHosts, Budget: budgetStore{db: db},
		},
	}
	configuredDrivers = drivers
	spool, err := grab.OpenSpool(filepath.Join(cfg.DataDir, "spool"))
	if err != nil {
		return nil, fmt.Errorf("server: artifact spool: %w", err)
	}
	grabs := grab.New(db, grab.Config{
		Spool: spool, Drivers: drivers, Fetcher: grab.NewSourceFetcher(source),
		Now: cfg.Now, Current: current,
	})
	// An installation that configured a source before this build has no RSS
	// schedule row yet. Seeding it here composes the one schedule a restart keeps:
	// an existing row is left untouched, so the stored instant is not rewritten.
	if err := seedRSSSchedule(db, now); err != nil {
		return nil, err
	}
	if err := seedPollSchedule(db, now); err != nil {
		return nil, err
	}
	if err := seedMetadataRefreshSchedule(db, now); err != nil {
		return nil, err
	}
	if err := recoverPolls(context.Background(), machine); err != nil {
		return nil, err
	}
	// The ready-time installation identity: the same read the cookie name and the
	// cursors use, so a hello frame and a session response name the same install.
	var installID string
	var restoreEpoch int64
	if err := db.Read(context.Background(), func(tx *sql.Tx) error {
		installation, err := storedb.New(tx).GetInstallation(context.Background())
		installID, restoreEpoch = installation.InstallID, installation.RestoreEpoch
		return err
	}); err != nil {
		return nil, err
	}
	hub = events.New(events.Config{Boot: runtime.Boot(),
		InstallID:    installID,
		RestoreEpoch: restoreEpoch,
		Now:          cfg.Now,
		// The bounded resync seam: one count per stream overflow resync,
		// on the publisher's goroutine, never blocking.
		ResyncHook: metrics.resync,
		// The one current-authority decision, over the same store the guard reads:
		// every frame and heartbeat re-runs it, and nothing here caches a grant.
		Revalidate: func(ctx context.Context, ref auth.CredentialRef) (auth.Principal, time.Time, error) {
			return auth.Revalidate(ctx, db, ref, now(), current)
		},
		Log: func(reason string, kv ...any) {
			if log != nil {
				log.Warn("event stream", append([]any{"reason", reason}, kv...)...)
			}
		},
	})
	roots := fileplace.NewRegistry()
	if path := os.Getenv("BOXSET_MEDIA_ROOT"); path != "" {
		id := os.Getenv("BOXSET_MEDIA_ROOT_ID")
		if id == "" {
			id = "media"
		}
		if err := roots.Register(fileplace.RootID(id), path); err != nil {
			return nil, err
		}
		_, _ = roots.ObserveRoot(context.Background(), fileplace.RootID(id))
	}
	if err := db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(), `SELECT id, path FROM fileplace_root ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, path string
			if err := rows.Scan(&id, &path); err != nil {
				return err
			}
			if err := roots.Register(fileplace.RootID(id), path); err != nil {
				return err
			}
			_, _ = roots.ObserveRoot(context.Background(), fileplace.RootID(id))
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	placer := fileplace.NewPlacer(roots, db)
	importer := &identify.Importer{
		DB: db, Identifier: identify.NewIdentifier(parser, engine), Library: lib,
		Roots: roots, Placer: placer, Now: now, Prober: identify.PackagedProber(),
	}
	importer.Locate = func(ctx context.Context, clientID, itemID string) (client.SelectedMember, error) {
		if configuredDrivers == nil {
			return client.SelectedMember{}, errors.New("server: clients unavailable")
		}
		driver, err := configuredDrivers.Driver(ctx, clientID)
		if err != nil {
			return client.SelectedMember{}, err
		}
		member, locateErr := driver.Locate(ctx, client.ItemRef{ClientID: clientID, ItemID: itemID})
		if locateErr == nil && member.State != "" && member.ContentPath != "" {
			return member, nil
		}
		// A completed item lives in client history, not its queue (SABnzbd
		// final output): the poller's observation is the same correlated
		// evidence, so consult it before reporting the item missing.
		if poller, ok := driver.(client.Poller); ok {
			if observations, pollErr := poller.Observe(ctx); pollErr == nil {
				for _, observation := range observations {
					if observation.ClientID == clientID && observation.ItemID == itemID {
						return client.SelectedMember(observation), nil
					}
				}
			}
		}
		return member, locateErr
	}
	startImport = func(ctx context.Context, clientID string) (identify.ImportReport, error) {
		return importer.StartClient(ctx, clientID)
	}
	provider = metadata.NewClient(db, httpClient, secrets, metadata.Config{
		EnvKey:         cfg.MetadataEnvKey,
		TVDBProjectKey: cfg.TVDBProjectKey,
		TVDBChannel:    cfg.TVDBChannel,
		Authorize:      recheck(auth.RightProvidersManage),
	})
	posters = media.NewPosterCache(
		posterSource{metadata: provider}, posterRights{metadata: provider},
		64<<20, media.MaxPosterBytes,
	)
	// Private artwork publication shares this installation's store, provider
	// client and data directory: one fetch/encode owner, not a second client.
	cacheRoot := filepath.Join(cfg.DataDir, "cache", "artwork")
	// Attempt custody and staging are operational state, not rebuildable cache:
	// Clear traverses only the artwork byte namespace.
	runtimeRoot := filepath.Join(cfg.DataDir, "cache", "artwork-runtime")
	attempts, err := media.NewAttempts(filepath.Join(runtimeRoot, "attempts"))
	if err != nil {
		return nil, fmt.Errorf("server: artwork attempts: %w", err)
	}
	budget := media.NewBudget(2 * media.PreparationCost())
	runner := &media.Runner{
		StageRoot: filepath.Join(runtimeRoot, "staging"), Attempts: attempts, Budget: budget,
		WorkerReservation: media.PreparationCost(), Timeout: 2 * time.Minute,
	}
	artwork, err = media.NewPublisher(db, cacheRoot, cfg.URLBase,
		posterRights{metadata: provider}, artworkSource{metadata: provider}, runner)
	if err != nil {
		return nil, fmt.Errorf("server: artwork publisher: %w", err)
	}
	return &Effects{
		DB:       db,
		Jobs:     runtime,
		Outbound: httpClient,
		Library:  lib,
		Metadata: provider,
		Setup:    setup,
		Sessions: setup.Sessions(),
		Keys:     setup.Sessions().Keys(),
		Hub:      hub,
		Indexer:  source,
		Posters:  posters,
		Artwork:  artwork,
		Refresh:  media.NewRefreshService(artwork),
		Grab:     grabs,
		Spool:    spool,
		Clients:  configs,
		Secrets:  secrets,
		Drivers:  drivers,
		Queue:    machine,
		Roots:    roots,
		Placer:   placer,
		Identify: importer,
		Log:      log,
		Files:    files.New(db, files.Config{}),
		Interop:  interopSvc,
		Decision: engine,
		Metrics:  metrics,
	}, nil
}

// budgetStore persists the outbound limiter cache in the installation store.
type budgetStore struct{ db *store.DB }

func (b budgetStore) LoadBudget(ctx context.Context) ([]outbound.BudgetRecord, error) {
	var out []outbound.BudgetRecord
	err := b.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT key, policy_kind, configured, rate_limit, burst, tokens,
			last_used_ms, hold_until_ms, window_s, revision FROM outbound_budget`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var record outbound.BudgetRecord
			var configured int64
			if err := rows.Scan(&record.Key, &record.PolicyKind, &configured, &record.Limit,
				&record.Burst, &record.Tokens, &record.LastUsed, &record.HoldUntil,
				&record.Window, &record.Revision); err != nil {
				return err
			}
			record.Configured = configured == 1
			out = append(out, record)
		}
		return rows.Err()
	})
	return out, err
}

func (b budgetStore) SaveBudget(ctx context.Context, record outbound.BudgetRecord) error {
	kind := record.PolicyKind
	if kind == "" {
		kind = "own"
	}
	return b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO outbound_budget
			(key, policy_kind, configured, rate_limit, burst, tokens, last_used_ms, hold_until_ms, window_s, revision, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET
				policy_kind = excluded.policy_kind, configured = excluded.configured,
				rate_limit = excluded.rate_limit, burst = excluded.burst, tokens = excluded.tokens,
				last_used_ms = excluded.last_used_ms, hold_until_ms = excluded.hold_until_ms,
				window_s = excluded.window_s, revision = excluded.revision,
				updated_at = excluded.updated_at`,
			record.Key, kind, boolInt(record.Configured), record.Limit, record.Burst, record.Tokens,
			record.LastUsed, record.HoldUntil, record.Window, record.Revision, time.Now().Unix())
		return err
	})
}

func (b budgetStore) DeleteBudget(ctx context.Context, key string) error {
	return b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM outbound_budget WHERE key = ?`, key)
		return err
	})
}

// boolInt is SQLite's boolean representation for this owner's raw statements.
func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// installZone is the zone the installation's daily rules keep their wall clock
// in: TZ when it names a loadable zone, UTC otherwise. The command imports
// time/tzdata, so a container without a zone database still resolves one.
func installZone(log *slog.Logger) *time.Location {
	name := os.Getenv("TZ")
	if name == "" {
		return time.UTC
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		// A zone that cannot be loaded is recorded, not guessed at: the rule keeps
		// UTC until the owner fixes TZ.
		if log != nil {
			log.Warn("job runtime", "reason", "zone_unavailable", "zone", name)
		}
		return time.UTC
	}
	return location
}

// stopDeadline bounds the stop of the jobs runtime at two seconds before the
// parent's drain deadline, so the store still has time to close after it.
func stopDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, deadline.Add(-2*time.Second))
	}
	return context.WithCancel(ctx)
}

// KindIndexerRSS is the scheduled configured RSS pass.
const KindIndexerRSS = "indexer.rss"

const (
	rssMaxAttempts  = 3
	rssDeadline     = 60 * time.Second
	rssIntervalSecs = indexer.RSSIntervalSeconds
)

// seedRSSSchedule writes the RSS schedule once when an installation already has
// a configured source but no schedule row, which is what an upgrade from a build
// without the row looks like. The insert is keyed by name, so a restart keeps
// the stored next-due instant and a fresh install seeds on its first source.
func seedRSSSchedule(db *store.DB, now func() time.Time) error {
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		q := storedb.New(tx)
		sources, err := q.ListIndexers(context.Background())
		if err != nil || len(sources) == 0 {
			return err
		}
		_, err = q.InsertScheduleIfAbsent(context.Background(), storedb.InsertScheduleIfAbsentParams{
			Name: KindIndexerRSS, Kind: KindIndexerRSS, Rule: "interval",
			IntervalS: sql.NullInt64{Int64: rssIntervalSecs, Valid: true},
			NextDueAt: now().Unix(),
		})
		return err
	})
}

// KindClientPoll is the scheduled per-client observation pass.
const KindClientPoll = "client.poll"

const (
	pollMaxAttempts = 3
	pollDeadline    = 45 * time.Second
)

// seedPollSchedule writes the client-poll schedule once when an installation
// has a configured client. The one stored interval is the queue's clamped poll
// interval, so the schedule and a manual poll agree.
func seedPollSchedule(db *store.DB, now func() time.Time) error {
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		var clients int
		if err := tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM client_config`).Scan(&clients); err != nil {
			return err
		}
		if clients == 0 {
			return nil
		}
		interval, err := queue.ReadPollInterval(context.Background(), tx)
		if err != nil {
			return err
		}
		q := storedb.New(tx)
		_, err = q.InsertScheduleIfAbsent(context.Background(), storedb.InsertScheduleIfAbsentParams{
			Name: KindClientPoll, Kind: KindClientPoll, Rule: "interval",
			IntervalS: sql.NullInt64{Int64: interval, Valid: true},
			NextDueAt: now().Unix(),
		})
		return err
	})
}

// recoverPolls leaves every poll a crash left running idle without advancing the
// generation: the observations already stored under it stay ordered.
func recoverPolls(ctx context.Context, machine *queue.Machine) error {
	var clients []string
	if err := machine.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT client_id FROM download_poll WHERE state = 'running'`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			clients = append(clients, id)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, id := range clients {
		if err := machine.RecoverPoll(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// restoredObservationPage is one bounded read of the restored observations;
// maxRestoredObservations bounds the whole reconcile loop.
const (
	restoredObservationPage = 50
	maxRestoredObservations = 1000
)

// reconcileRestored resolves the client items a restored queue never tracked
// before automation resumes. Only enabled clients are reconciled: a disabled
// client has no driver to ask, so its review row waits for re-enable. The loop
// drains every cursor page under one bound instead of stopping at the first
// page. Beyond the bound the remainder stays the retained unknown review: those
// rows own no queue work, so a boot converges instead of failing forever. An
// item the client no longer holds stays the retained unknown review; a
// transport refusal is returned so the caller does not claim reconciliation
// succeeded.
func reconcileRestored(ctx context.Context, machine *queue.Machine, drivers grab.DriverSource) error {
	if machine == nil || drivers == nil {
		return nil
	}
	var afterID int64
	for seen := 0; ; {
		observations, cursor, err := machine.EnabledUntrackedObservations(ctx, afterID, restoredObservationPage)
		if err != nil {
			return err
		}
		if len(observations) == 0 {
			return nil
		}
		seen += len(observations)
		if seen > maxRestoredObservations {
			return nil
		}
		restored := make([]identify.RestoredObservation, 0, len(observations))
		for _, observation := range observations {
			restored = append(restored, identify.RestoredObservation{
				ClientID: observation.ClientID, ItemID: observation.ItemID, Name: observation.Name,
				State: observation.State, Reason: observation.Reason,
			})
		}
		_, _, err = identify.ReconcileRestored(ctx, identify.ReviewRestored(restored, nil),
			func(ctx context.Context, clientID, itemID string) (client.SelectedMember, error) {
				driver, err := drivers.Driver(ctx, clientID)
				if err != nil {
					return client.SelectedMember{}, err
				}
				return driver.Locate(ctx, client.ItemRef{ClientID: clientID, ItemID: itemID})
			})
		if err != nil {
			return err
		}
		if len(observations) < restoredObservationPage {
			return nil
		}
		if cursor <= afterID {
			return fmt.Errorf("server: restored observation cursor stalled at %d", cursor)
		}
		afterID = cursor
	}
}

// retryPendingImports starts the bounded import pass for every enabled client.
// It runs before each poll, so a crash that left an item import_pending is
// retried on startup and on every later pass instead of waiting for a new
// completion. One client's failure is logged and never stops its siblings.
func retryPendingImports(ctx context.Context, db *store.DB, log *slog.Logger, startImport func(context.Context, string) error) {
	if startImport == nil {
		return
	}
	var clients []string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM client_config WHERE enabled = 1 ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			clients = append(clients, id)
		}
		return rows.Err()
	}); err != nil {
		if log != nil {
			log.Warn("pending import retry skipped", "reason", "clients_unavailable")
		}
		return
	}
	for _, id := range clients {
		if err := startImport(ctx, id); err != nil && log != nil {
			log.Warn("pending import retry failed", "client", id, "error", err)
		}
	}
}

// pollHandler observes every enabled client once. One client's refusal leaves
// its siblings polled, and publication happens only after the poll transaction
// committed. The pending-import pass runs before the poll, so a restart
// retries import_pending rows. A completion in this pass starts that client's
// import after the observation committed, so Importing is the actual start the
// cohort measures; a failed start is logged and makes the pass retry.
func pollHandler(machine *queue.Machine, drivers func() grab.DriverSource, db *store.DB, log *slog.Logger, startImport func(context.Context, string) error) jobs.Handler {
	return jobs.Handler{
		Kind:        KindClientPoll,
		Class:       jobs.ClassOptional,
		Lane:        jobs.LaneBackground,
		RunNow:      true,
		MaxAttempts: pollMaxAttempts,
		Deadline:    pollDeadline,
		Run: func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
			retryPendingImports(ctx, db, log, startImport)
			source := drivers()
			if source == nil {
				return jobs.Outcome{Result: jobs.Failed, Reason: "clients_unavailable"}
			}
			var clients []string
			if err := db.Read(ctx, func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(ctx, `SELECT id FROM client_config WHERE enabled = 1 ORDER BY id`)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var id string
					if err := rows.Scan(&id); err != nil {
						return err
					}
					clients = append(clients, id)
				}
				return rows.Err()
			}); err != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "poll_clients_unavailable"}
			}
			observed, completed, failed := 0, 0, 0
			for _, id := range clients {
				driver, err := source.Driver(ctx, id)
				if err != nil {
					failed++
					continue
				}
				poller, ok := driver.(client.Poller)
				if !ok {
					failed++
					continue
				}
				report, err := machine.Poll(ctx, id, poller)
				if err != nil {
					failed++
					continue
				}
				observed += report.Observed
				completed += report.Completed
				if report.Completed > 0 && startImport != nil {
					if err := startImport(ctx, id); err != nil {
						failed++
						if log != nil {
							log.Warn("completed import start failed", "client", id, "error", err)
						}
					}
				}
			}
			params := map[string]string{"observed": fmt.Sprint(observed), "completed": fmt.Sprint(completed), "failed": fmt.Sprint(failed)}
			if failed > 0 {
				return jobs.Outcome{Result: jobs.Retry, Reason: "poll_incomplete", Params: params}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "poll_complete", Params: params}
		},
	}
}

// rssHandler runs each enabled source's bounded RSS pass and hands the retained
// releases to the one production decision engine. One source failing records that
// source's status and leaves its siblings running; it never becomes a no_result.
func rssHandler(source func() *indexer.Source, db *store.DB, engine *decision.Engine, parser *parse.Parser) jobs.Handler {
	return jobs.Handler{
		Kind:        KindIndexerRSS,
		Class:       jobs.ClassOptional,
		Lane:        jobs.LaneBackground,
		RunNow:      true,
		MaxAttempts: rssMaxAttempts,
		Deadline:    rssDeadline,
		Run: func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
			owner := source()
			if owner == nil {
				return jobs.Outcome{Result: jobs.Failed, Reason: "indexer_unavailable"}
			}
			settings, err := owner.Settings(ctx)
			if err != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "rss_settings_unavailable"}
			}
			if _, enabled := indexer.RSSMinutes(settings.Minutes); !enabled {
				return jobs.Outcome{Result: jobs.Succeeded, Reason: "rss_disabled"}
			}
			sources, err := owner.List(ctx)
			if err != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "rss_sources_unavailable"}
			}
			var park func(context.Context, func(context.Context) error) error
			if attempt != nil {
				park = attempt.Wait
			}
			decided := 0
			failed := 0
			for _, configured := range sources {
				if !configured.Enabled {
					continue
				}
				var result indexer.RSSResult
				var err error
				if configured.Kind == "btn" || configured.Kind == "filelist" || configured.Kind == "hdbit" || configured.Kind == "ptp" || configured.Kind == "torrentpotato" {
					switch configured.Kind {
					case "btn":
						result, err = owner.BTNRSS(ctx, configured.ID, settings.Minutes, park)
					case "hdbit":
						result, err = owner.HDBitsRSS(ctx, configured.ID, settings.Minutes, park)
					case "ptp":
						result, err = owner.PTPRSS(ctx, configured.ID, settings.Minutes, park)
					case "torrentpotato":
						result, err = owner.TorrentPotatoRSS(ctx, configured.ID, settings.Minutes, park)
					default:
						result, err = owner.FileListRSS(ctx, configured.ID, settings.Minutes, park)
					}
					if err != nil && len(result.Releases) > 0 {
						good, bad := decideRSS(ctx, db, owner, engine, parser, configured.ID, result.Releases)
						decided += good
						failed += bad + 1
						continue
					}
				} else {
					result, err = owner.RSS(ctx, configured.ID, settings.Minutes, park)
				}
				if errors.Is(err, indexer.ErrSourceUnhealthy) {
					// A source that recorded a failure is not a clean skip: the pass
					// stays incomplete until that source recovers.
					failed++
					continue
				}
				if errors.Is(err, indexer.ErrSourceDisabled) {
					// A source that was never tested, or whose configuration
					// forbids use, is skipped for this pass instead of failing
					// every pass until it recovers.
					continue
				}
				if err != nil {
					failed++
					continue
				}
				good, bad := decideRSS(ctx, db, owner, engine, parser, configured.ID, result.Releases)
				decided += good
				failed += bad
			}
			params := map[string]string{"decided": fmt.Sprint(decided), "failed": fmt.Sprint(failed)}
			if failed > 0 {
				return jobs.Outcome{Result: jobs.Retry, Reason: "rss_incomplete", Params: params}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "rss_complete", Params: params}
		},
	}
}

// TestBTNIndexer is the BTN arm of TestIndexer: a btn source runs its
// JSON-RPC exchange, every other kind keeps the caps Test beside it.
func (s *Server) TestBTNIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	if configured.Kind != "btn" {
		return s.TestIndexer(ctx, id)
	}
	caps, status, err := b.Indexer.BTNTest(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// TestFileListIndexer is the FileList arm of TestIndexer: a filelist source
// runs its Basic-auth JSON exchange, every other kind keeps the caps Test
// beside it.
func (s *Server) TestFileListIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	if configured.Kind != "filelist" {
		return s.TestIndexer(ctx, id)
	}
	caps, status, err := b.Indexer.FileListTest(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// TestHDBitsIndexer is the HDBits arm of TestIndexer: an hdbit source
// runs its Basic-auth JSON exchange, every other kind keeps the caps Test
// beside it.
func (s *Server) TestHDBitsIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	if configured.Kind != "hdbit" {
		return s.TestIndexer(ctx, id)
	}
	caps, status, err := b.Indexer.HDBitsTest(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// TestPTPIndexer is the PassThePopcorn arm of TestIndexer: a ptp source
// runs its JSON exchange, every other kind keeps the caps Test beside it.
func (s *Server) TestPTPIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	if configured.Kind != "ptp" {
		return s.TestIndexer(ctx, id)
	}
	caps, status, err := b.Indexer.PTPTest(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// TestTorrentPotatoIndexer is the TorrentPotato arm of TestIndexer: a
// torrentpotato source runs its recent-form exchange, every other kind
// keeps the caps Test beside it.
func (s *Server) TestTorrentPotatoIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	if configured.Kind != "torrentpotato" {
		return s.TestIndexer(ctx, id)
	}
	caps, status, err := b.Indexer.TorrentPotatoTest(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// indexerSearch is the queue machine's re-search arm: a btn source is
// queried over its JSON-RPC arm, every other kind over the feed Search. A
// failed configuration read refuses instead of falling through to either.
func indexerSearch(source *indexer.Source) func(ctx context.Context, sourceID int64, query string) error {
	return func(ctx context.Context, sourceID int64, query string) error {
		configured, err := source.Get(ctx, indexer.SourceID(sourceID))
		if err != nil {
			return err
		}
		if configured.Kind == "btn" {
			_, err := source.BTNQuery(ctx, indexer.SourceID(sourceID), indexer.BTNFilter{Text: query})
			return err
		}
		if configured.Kind == "filelist" {
			_, err := source.FileListQuery(ctx, indexer.SourceID(sourceID), indexer.FileListFilter{Text: query})
			return err
		}
		if configured.Kind == "hdbit" {
			_, err := source.HDBitsQuery(ctx, indexer.SourceID(sourceID), indexer.HDBitsFilter{Text: query})
			return err
		}
		if configured.Kind == "ptp" {
			_, err := source.PTPQuery(ctx, indexer.SourceID(sourceID), indexer.PTPFilter{Text: query})
			return err
		}
		if configured.Kind == "torrentpotato" {
			_, err := source.TorrentPotatoQuery(ctx, indexer.SourceID(sourceID), indexer.TorrentPotatoFilter{Text: query})
			return err
		}
		_, err = source.Search(ctx, indexer.SourceID(sourceID), query)
		return err
	}
}

// KindMetadataRefresh is the scheduled provider refresh sweep. It refreshes
// only titles whose selected source window has closed or whose projection is
// already stale; a provider outage leaves the independent library untouched.
const KindMetadataRefresh = "metadata.refresh"

const (
	metadataRefreshInterval    = 24 * time.Hour
	metadataRefreshLead        = 7 * 24 * time.Hour
	metadataRefreshDeadline    = 2 * time.Minute
	metadataRefreshMaxAttempts = 2
	metadataRefreshBatch       = 25
	metadataRefreshMaxPerRun   = 500
)

// seedMetadataRefreshSchedule writes the refresh schedule once. The due sweep
// itself decides which titles are older than the six-month window.
func seedMetadataRefreshSchedule(db *store.DB, now func() time.Time) error {
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := storedb.New(tx).InsertScheduleIfAbsent(context.Background(), storedb.InsertScheduleIfAbsentParams{
			Name: KindMetadataRefresh, Kind: KindMetadataRefresh, Rule: "interval",
			IntervalS: sql.NullInt64{Int64: int64(metadataRefreshInterval / time.Second), Valid: true},
			NextDueAt: now().Unix(),
		})
		return err
	})
}

// movieRefreshClient is the scheduled sweep's provider seam, so the due set
// and cache invalidation are provable without a live provider.
type movieRefreshClient interface {
	Status(context.Context) (metadata.KeyStatus, error)
	RefreshMovie(context.Context, metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error)
}

func metadataRefreshHandler(provider func() movieRefreshClient, posters func() *media.PosterCache, db *store.DB, now func() time.Time) jobs.Handler {
	return jobs.Handler{
		Kind:        KindMetadataRefresh,
		Class:       jobs.ClassOptional,
		Lane:        jobs.LaneBackground,
		RunNow:      true,
		MaxAttempts: metadataRefreshMaxAttempts,
		Deadline:    metadataRefreshDeadline,
		Run: func(ctx context.Context, _ *jobs.Attempt) jobs.Outcome {
			client := provider()
			if client == nil {
				return jobs.Outcome{Result: jobs.Failed, Reason: "metadata_unavailable"}
			}
			status, err := client.Status(ctx)
			if err != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "metadata_status_unavailable"}
			}
			if !status.Configured {
				return jobs.Outcome{Result: jobs.Succeeded, Reason: "metadata_key_missing"}
			}
			if status.Unreadable {
				return jobs.Outcome{Result: jobs.Succeeded, Reason: "metadata_key_unreadable"}
			}
			cache := posters()
			var refreshed, stale, rights, failed, processed int
			var after int64
			for processed < metadataRefreshMaxPerRun {
				due, err := dueMetadataTitles(ctx, db, now().Unix(), metadataRefreshBatch, after, true)
				if err != nil {
					return jobs.Outcome{Result: jobs.Retry, Reason: "metadata_refresh_read_failed"}
				}
				for _, id := range due {
					after = id
					if _, err := client.RefreshMovie(ctx, metadata.MovieRefreshRequest{TitleID: id}); err != nil {
						switch {
						case errors.Is(err, metadata.ErrRightsUnavailable):
							rights++
						case errors.Is(err, metadata.ErrProvider), errors.Is(err, metadata.ErrNotFound):
							stale++
						default:
							failed++
						}
						continue
					}
					if cache != nil {
						cache.Invalidate(id)
					}
					refreshed++
				}
				processed += len(due)
				if len(due) < metadataRefreshBatch {
					break
				}
			}
			params := map[string]string{
				"refreshed": fmt.Sprint(refreshed), "stale": fmt.Sprint(stale),
				"rights_unavailable": fmt.Sprint(rights), "failed": fmt.Sprint(failed),
				"processed": fmt.Sprint(processed),
			}
			if failed > 0 {
				return jobs.Outcome{Result: jobs.Retry, Reason: "metadata_refresh_incomplete", Params: params}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "metadata_refresh_complete", Params: params}
		},
	}
}

// dueMetadataTitles lists movies whose selected current window closes inside
// the shared lead, plus stale projections, bounded to one batch. Terminated and
// unavailable observations are never selected; an expired observation is
// selected only when the sweep was admitted fresh valid access. The lead renews
// a title before the boundary instead of letting it expire first.
func dueMetadataTitles(ctx context.Context, db *store.DB, at int64, limit int, after int64, includeExpired bool) ([]int64, error) {
	var out []int64
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT t.id FROM title t
			LEFT JOIN metadata_title_observation o ON o.id = (
				SELECT MAX(id) FROM metadata_title_observation
				WHERE title_id = t.id AND field = 'metadata_id')
			WHERE t.kind = 'movie' AND t.metadata_id IS NOT NULL AND t.id > ?
			  AND (
			    (o.id IS NULL AND t.metadata_state != 'unavailable')
			    OR (o.eligibility = 'current' AND t.metadata_state != 'unavailable'
			      AND (t.metadata_state = 'stale' OR o.expires_at IS NULL OR o.expires_at <= ?))
			    OR (o.eligibility = 'expired' AND o.origin != 'independent' AND ?)
			  )
			ORDER BY t.id LIMIT ?`, after, at+int64(metadataRefreshLead/time.Second), includeExpired, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

// decideRSS resolves each retained release's namespaced identity to one
// canonical movie title and commits the pass per title in its own transaction.
// A release whose identity is missing, invalid or in conflict reaches no title
// and is never selected; its evidence stays retained.
func decideRSS(ctx context.Context, db *store.DB, owner *indexer.Source, engine *decision.Engine, parser *parse.Parser, sourceID indexer.SourceID, releases []indexer.Release) (int, int) {
	decided, failed := 0, 0
	byTitle := map[int64][]decision.Release{}
	for _, release := range releases {
		var target decision.ReleaseTarget
		err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			target, err = decision.ResolveReleaseTarget(ctx, tx, parser, decision.RetainedRelease{
				Ref:   release.Ref.Key,
				Title: release.Title,
				Movie: identityFact(release.ProviderIdentities.Movie),
				IMDB:  identityFact(release.ProviderIdentities.IMDB),
				TVDB:  identityFact(release.ProviderIdentities.TVDB),
			})
			return err
		})
		if err != nil {
			// A target read that failed is not identity absence: the pass keeps the
			// failure so it never reports a clean completion.
			failed++
			owner.RecordFailure(ctx, sourceID, "decision_read_failed")
			continue
		}
		if target.TitleID == 0 {
			continue
		}
		byTitle[target.TitleID] = append(byTitle[target.TitleID], decision.Release{
			Ref: release.Ref.Key, Title: release.Title, Protocol: release.Protocol,
			IndexerPriority: release.IndexerPriority, Seeders: release.Seeders.Value,
			Peers: release.Peers.Value, AgeDays: release.AgeDays, SizeBytes: release.SizeBytes,
		})
	}
	for titleID, candidates := range byTitle {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := engine.Decide(ctx, tx, decision.DecideRequest{TitleID: titleID, Releases: candidates})
			return err
		})
		if err != nil {
			// A failed commit leaves no pass row; the source records that its good
			// item was not decided instead of reporting a clean pass.
			failed++
			owner.RecordFailure(ctx, sourceID, "decision_commit_failed")
			continue
		}
		decided++
	}
	return decided, failed
}

// MappingRelease projects one retained canonical Release onto the reviewed
// mapping owner's downward input. The same JSON body the decision owner reads
// supplies the namespaced facts, so mapping never keeps a second provider
// registry and never accepts a title-only fallback.
func MappingRelease(release indexer.Release) (library.MappingRelease, error) {
	body, err := json.Marshal(release)
	if err != nil {
		return library.MappingRelease{}, err
	}
	retained, err := decision.DecodeRetainedRelease(string(body))
	if err != nil {
		return library.MappingRelease{}, err
	}
	out := library.MappingRelease{Ref: retained.Ref, Title: retained.Title}
	for _, identity := range retained.ProviderIdentities() {
		out.Identities = append(out.Identities, library.MappingReleaseIdentity{
			Namespace: identity.Namespace, State: identity.State,
			Value: identity.Value, Source: identity.Source,
		})
	}
	return out, nil
}

// identityFact carries one retained provider fact into the decision owner's
// identity shape: its exact state, printed value and observation source.
func identityFact[T any](fact *indexer.Fact[T]) *decision.IdentityFact {
	if fact == nil {
		return nil
	}
	return &decision.IdentityFact{State: string(fact.State), Value: fmt.Sprint(fact.Value), Source: fact.Source}
}

// clientDrivers builds one configured client participant. The stored pin is
// selected on every call, so a rotated pin takes effect without rebuilding the
// composition.
type clientDrivers struct {
	configs *client.ConfigService
	http    *outbound.Client
	cfg     outbound.Config

	mu     sync.Mutex
	pinned map[string]*outbound.Client
}

func (d *clientDrivers) Driver(ctx context.Context, clientID string) (client.Driver, error) {
	cfg, _, err := d.configs.LoadConfig(ctx, clientID)
	if err != nil {
		return nil, err
	}
	httpClient := d.http
	if cfg.TLSPinSPKI != "" {
		httpClient, err = d.pinnedClient(ctx, cfg.TLSPinSPKI)
		if err != nil {
			return nil, err
		}
	}
	driver, err := client.NewDriver(ctx, d.configs, httpClient, cfg.TLSPinSPKI, clientID)
	if err != nil {
		return nil, err
	}
	return driver, nil
}

// pinnedClient retains one outbound client per confirmed pin: the pin is fixed
// on the transport at construction, so a safe read's merged flight carries it.
func (d *clientDrivers) pinnedClient(ctx context.Context, pin string) (*outbound.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pinned == nil {
		d.pinned = map[string]*outbound.Client{}
	}
	if existing, ok := d.pinned[pin]; ok {
		return existing, nil
	}
	cfg := d.cfg
	cfg.Transport = client.PinnedTransport(pin)
	built := outbound.New(cfg)
	if err := built.RestoreBudget(ctx); err != nil {
		return nil, err
	}
	d.pinned[pin] = built
	return built, nil
}

// Close ends every pin-scoped client before the shared client drains.
func (d *clientDrivers) Close(ctx context.Context) error {
	d.mu.Lock()
	clients := d.pinned
	d.pinned = nil
	d.mu.Unlock()
	var failures []error
	for _, pinned := range clients {
		if err := pinned.Close(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// --- Native series delegates ---
//
// The concrete Server is the api.SeriesService: every method below runs the
// landed Library/metadata owners over the attached Backend and publishes the
// library collection frame only after the underlying commit succeeded. The
// hub has no series-named frame in this composition, so a series commit
// publishes the library collection revision frame a Library reader already
// invalidates against; a failed or refused write publishes nothing.

func (s *Server) seriesBackend() (*Backend, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b, nil
}

// seriesPrincipal derives the domain principal from the request authority:
// the subject is the actor credential kind, and Manage holds exactly when
// the guard-attached principal carries library:manage. A request without
// either never gains capability here; the Library recheck decides use-time.
func seriesPrincipal(ctx context.Context) library.ScopePrincipal {
	p := library.ScopePrincipal{Manage: false}
	if actor, ok := auth.ActorFrom(ctx); ok {
		p.Subject = actor.Credential()
	}
	if principal, ok := auth.PrincipalFrom(ctx); ok {
		p.Manage = principal.Has(auth.RightLibraryManage)
	}
	return p
}

func (s *Server) publishSeries(ctx context.Context, b *Backend, titleID int64) {
	if b.Hub == nil {
		return
	}
	if revision, err := b.mediaListRevision(ctx); err == nil {
		b.Hub.Publish(events.Event{Name: events.NameMovie, Payload: api.EventMovie{ID: titleID, CollectionRevision: revision}})
	} else if b.Log != nil {
		b.Log.Warn("series frame dropped", "reason", "collection_revision_unavailable")
	}
}

// fetchSeriesObservation reads every season of one TMDB candidate through the
// one metadata client and decodes each page with the Library decoder. The
// combined observation is complete only when a missing season terminates the
// catalogue after at least one found season; a partial read stays partial.
func fetchSeriesObservation(ctx context.Context, client *metadata.Client, provider, id, order string) (library.CatalogueObservation, error) {
	if provider != "tmdb" {
		return library.CatalogueObservation{}, fmt.Errorf("%w: provider %q has no admitted series read", library.ErrSeriesUnsupported, provider)
	}
	var combined library.CatalogueObservation
	found := 0
	complete := false
	for season := 0; season <= 200; season++ {
		req := metadata.SeriesPageRequest{
			Provider: provider, ProviderID: id, Order: order, Season: season,
			Language: "en", Representation: "season_details", ConfigRevision: 1,
		}
		page, err := client.ReadSeriesPage(ctx, nil, req)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				if found > 0 {
					complete = true
					break
				}
				if season == 0 {
					continue
				}
			}
			return library.CatalogueObservation{}, err
		}
		obs, err := library.DecodeTMDBSeason(ctx, page, library.SeriesReadContext{
			Series:          library.ProviderRef{Provider: provider, ID: id},
			RequestedOrder:  order,
			RequestedSeason: season,
			Language:        "en",
			Representation:  "season_details",
			ConfigRevision:  1,
		})
		if err != nil {
			return library.CatalogueObservation{}, err
		}
		if found == 0 {
			combined = obs
			combined.Episodes = nil
		}
		combined.Episodes = append(combined.Episodes, obs.Episodes...)
		found++
	}
	if found == 0 {
		return library.CatalogueObservation{}, metadata.ErrNotFound
	}
	if complete {
		combined.Enumeration = library.EnumerationComplete
	} else {
		combined.Enumeration = library.EnumerationPartial
	}
	return combined, nil
}

// AddSeries adds one candidate: the catalogue is fetched and decoded first
// (a failed or unsupported fetch writes nothing), then membership, then the
// existing initializer. A partial or review proposal writes no authority and
// answers preview_not_ready, never a fabricated operation.
func (s *Server) AddSeries(ctx context.Context, req api.AddSeriesRequest) (api.SeriesOperation, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return api.SeriesOperation{}, err
	}
	if b.Metadata == nil {
		return api.SeriesOperation{}, api.NewProblem(503, "recovering")
	}
	// Fetch and decode first: a failed or unsupported candidate (including a
	// tvdb candidate, which has no admitted series read) writes nothing.
	obs, err := fetchSeriesObservation(ctx, b.Metadata, req.Candidate.Provider, req.Candidate.ID, "tmdb_default")
	if err != nil {
		return api.SeriesOperation{}, err
	}
	membership, err := b.Library.AddMembership(ctx, library.MembershipRequest{
		LibraryID:  library.LibraryID(req.LibraryID),
		MetadataID: req.Candidate.Provider + ":" + req.Candidate.ID,
		Kind:       "series",
		Name:       req.Title,
	})
	if err != nil {
		return api.SeriesOperation{}, err
	}
	init, err := b.Library.InitializeSeries(ctx, library.InitializeSeriesRequest{
		TitleID:     membership.TitleID,
		LibraryID:   library.LibraryID(req.LibraryID),
		Candidate:   library.ProviderRef{Provider: req.Candidate.Provider, ID: req.Candidate.ID},
		Order:       obs.RequestedOrder,
		SeriesType:  req.SeriesType,
		RequestID:   req.RequestID,
		Observation: obs,
	})
	if err != nil {
		return api.SeriesOperation{}, err
	}
	if init.OperationID < 1 {
		return api.SeriesOperation{}, api.NewProblem(409, "preview_not_ready")
	}
	s.publishSeries(ctx, b, int64(membership.TitleID))
	return api.SeriesOperation{
		ID: int64(init.OperationID), Revision: init.Revision, TitleID: int64(membership.TitleID),
		Action: "series_initialize.associate", State: "succeeded",
		Applied: int64(len(init.Proposal.Entries)), Total: int64(len(init.Proposal.Entries)),
		CreatedAt: time.Now().UTC(),
	}, nil
}

// SeriesOperationByID reads the one stored series_operation row.
func (s *Server) SeriesOperationByID(ctx context.Context, titleID, id int64) (api.SeriesOperation, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return api.SeriesOperation{}, err
	}
	if b.DB == nil {
		return api.SeriesOperation{}, api.NewProblem(503, "recovering")
	}
	var op api.SeriesOperation
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		var slot sql.NullInt64
		var reason sql.NullString
		var created int64
		err := tx.QueryRowContext(ctx, `
			SELECT id, revision, title_id, slot_id, action, state, applied, total, reason, created_at
			FROM series_operation WHERE id = ? AND title_id = ?`, id, titleID).
			Scan(&op.ID, &op.Revision, &op.TitleID, &slot, &op.Action, &op.State, &op.Applied, &op.Total, &reason, &created)
		if err != nil {
			return err
		}
		if slot.Valid {
			v := slot.Int64
			op.SlotID = &v
		}
		op.Reason = reason.String
		op.CreatedAt = time.Unix(created, 0).UTC()
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return api.SeriesOperation{}, library.ErrNotFound
	}
	return op, err
}

func apiHealthView(h library.SourceHealth) api.SourceHealth {
	return api.SourceHealth{
		State: h.State, AuthorityRevision: h.AuthorityRevision, Tier: h.Tier,
		LastAcceptedAt: h.LastAcceptedAt, LastAttemptAt: h.LastAttemptAt,
		RetryAt: h.RetryAt, NextDueAt: h.NextDueAt, ExpiresAt: h.ExpiresAt,
		Reason: h.Reason, FeedCheckpoint: h.FeedCheckpoint,
	}
}

func apiScopeView(sc library.SeriesScope) api.SeriesScope {
	rule := api.FutureRule{Kind: sc.FutureRule.Kind, MappingRevision: sc.FutureRule.MappingRevision}
	if len(sc.FutureRule.Seasons) > 0 {
		rule.Seasons = append([]int(nil), sc.FutureRule.Seasons...)
	}
	return api.SeriesScope{
		ID: int64(sc.ID), Revision: sc.Revision, TitleID: sc.TitleID, SlotID: sc.SlotID,
		Preset: sc.Preset, DesiredSetRevision: sc.DesiredSetRevision, FutureRule: rule,
		Follow: sc.Follow, StopReason: sc.StopReason,
	}
}

// SeriesAuthority composes slots, their scopes and stored source health.
func (s *Server) SeriesAuthority(ctx context.Context, titleID int64) (api.SeriesAuthority, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return api.SeriesAuthority{}, err
	}
	slots, err := b.Library.TitleSlots(ctx, library.TitleID(titleID))
	if err != nil {
		return api.SeriesAuthority{}, err
	}
	out := api.SeriesAuthority{TitleID: titleID, Slots: make([]api.SeriesSlot, 0, len(slots))}
	out.Health = api.SourceHealth{State: library.SourceUnavailable}
	stored, merr := b.Library.ReadSeriesMetadata(ctx, titleID, time.Now())
	switch {
	case merr == nil:
		out.Health = apiHealthView(stored.Health)
		out.Provider = stored.Observation.Series.Provider
		out.ProviderID = stored.Observation.Series.ID
	case errors.Is(merr, sql.ErrNoRows), errors.Is(merr, library.ErrSeriesRefreshUnsupported):
		// No established source yet: the unavailable health above stands.
	default:
		return api.SeriesAuthority{}, merr
	}
	for _, slot := range slots {
		view := api.SeriesSlot{SlotID: int64(slot.ID), Label: slot.Label, Profile: slot.Profile, Primary: slot.Primary}
		if scope, err := b.Library.ReadSeriesScope(ctx, titleID, int64(slot.ID)); err == nil {
			mapped := apiScopeView(scope)
			view.Scope = &mapped
		} else if !errors.Is(err, library.ErrNotFound) {
			if b.Log != nil {
				b.Log.Warn("series authority scope read", "reason", "scope_unavailable", "title", titleID, "slot", slot.ID)
			}
			return api.SeriesAuthority{}, err
		}
		out.Slots = append(out.Slots, view)
	}
	return out, nil
}

// WantedSeries pages the scoped Wanted query at the captured boundary.
func (s *Server) WantedSeries(ctx context.Context, q library.WantedQuery) (library.WantedPage, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.WantedPage{}, err
	}
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = time.Now().Unix()
	}
	if q.EvaluationZone == "" {
		q.EvaluationZone = installZone(nil).String()
	}
	return b.Library.Wanted(ctx, q)
}

// syncSeriesWanted recomputes one slot's Wanted projection after a committed
// scope or mapping change, so the read model the Wanted query serves matches
// the membership that just committed.
func syncSeriesWanted(ctx context.Context, b *Backend, titleID, slotID int64) error {
	if b.DB == nil {
		return api.ErrProjectionSyncFailed
	}
	if slotID < 1 {
		return library.ErrNotFound
	}
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		return library.SyncSeriesWantedProjection(ctx, tx, titleID, slotID, time.Now().Unix(), installZone(nil).String())
	}); err != nil {
		return fmt.Errorf("%w: %v", api.ErrProjectionSyncFailed, err)
	}
	return nil
}

// The principal is derived from the request authority (seriesPrincipal):
// the Library rechecks the actor's right inside its write transaction, and
// the domain's own admission stays the permission truth.
func (s *Server) PreviewSeriesScope(ctx context.Context, titleID int64, change library.ScopeChange) (library.ScopePreview, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.ScopePreview{}, err
	}
	return b.Library.PreviewScope(ctx, seriesPrincipal(ctx), titleID, change)
}

func (s *Server) ApplySeriesScope(ctx context.Context, titleID, previewID, expectedRevision int64, requestID string) (library.ScopeOperation, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.ScopeOperation{}, err
	}
	op, err := b.Library.ApplyScope(ctx, seriesPrincipal(ctx), titleID, previewID, expectedRevision, requestID)
	if err == nil {
		var slotID int64
		if b.DB != nil {
			if rerr := b.DB.Read(ctx, func(tx *sql.Tx) error {
				return tx.QueryRowContext(ctx, `SELECT slot_id FROM scope_operation WHERE id = ?`, previewID).Scan(&slotID)
			}); rerr != nil {
				if b.Log != nil {
					b.Log.Warn("series wanted projection sync", "reason", "slot_unavailable", "title", titleID)
				}
				return op, rerr
			}
		}
		if serr := syncSeriesWanted(ctx, b, titleID, slotID); serr != nil {
			if b.Log != nil {
				b.Log.Warn("series wanted projection sync", "reason", "sync_failed", "title", titleID, "slot", slotID)
			}
			return op, serr
		}
		s.publishSeries(ctx, b, titleID)
	}
	return op, err
}

// FollowSeries dispatches durable Follow for one sealed scope operation
// through the real indexer owner and this Server's slot-automation recheck.
func (s *Server) FollowSeries(ctx context.Context, titleID, scopeID int64) (api.SeriesFollow, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return api.SeriesFollow{}, err
	}
	if b.DB == nil {
		return api.SeriesFollow{}, api.NewProblem(503, "recovering")
	}
	var scopeTitle int64
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT title_id FROM scope_operation WHERE id = ?`, scopeID).Scan(&scopeTitle)
	}); err != nil || scopeTitle != titleID {
		return api.SeriesFollow{}, library.ErrFollowNotFound
	}
	if b.Indexer == nil {
		return api.SeriesFollow{}, library.ErrFollowDependency
	}
	dispatch, err := b.Library.DispatchFollow(ctx, seriesPrincipal(ctx), b.Indexer, s, scopeID)
	if err != nil {
		return api.SeriesFollow{}, err
	}
	if dispatch.Work.TitleID != titleID {
		return api.SeriesFollow{}, library.ErrFollowNotFound
	}
	s.publishSeries(ctx, b, titleID)
	op := dispatch.Operation
	return api.SeriesFollow{
		WorkID: dispatch.Work.ID, State: dispatch.Work.State, Reason: dispatch.Work.Reason, SearchID: dispatch.SearchID,
		Operation: api.SeriesOperation{
			ID: int64(op.ID), Revision: op.Revision, TitleID: titleID, SlotID: &dispatch.Work.SlotID,
			Action: op.Action, State: op.State, Applied: op.Applied, Total: op.Total, Reason: op.Reason,
			CreatedAt: time.Unix(op.CreatedAt, 0).UTC(),
		},
	}, nil
}

// PrepareSeriesMapping fetches the established series catalogue and stages
// its correspondence through the reviewed mapping owner. The candidate
// identity comes from the stored observation, never from the request: the
// browser names provider, order and CAS only.
func (s *Server) PrepareSeriesMapping(ctx context.Context, titleID int64, req api.PrepareMappingRequest) (library.MappingPreparation, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.MappingPreparation{}, err
	}
	if b.Metadata == nil || b.DB == nil {
		return library.MappingPreparation{}, api.NewProblem(503, "recovering")
	}
	stored, err := b.Library.ReadSeriesMetadata(ctx, titleID, time.Now())
	if err != nil {
		return library.MappingPreparation{}, err
	}
	candidate := stored.Observation.Series
	if candidate.Provider != req.Provider {
		return library.MappingPreparation{}, library.ErrMappingConflict
	}
	obs, err := fetchSeriesObservation(ctx, b.Metadata, req.Provider, candidate.ID, req.Order)
	if err != nil {
		return library.MappingPreparation{}, err
	}
	var titleName string
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT name FROM title WHERE id = ?`, titleID).Scan(&titleName)
	}); err != nil {
		return library.MappingPreparation{}, err
	}
	return b.Library.PrepareMapping(ctx, library.PrepareMappingRequest{
		TitleID: titleID,
		Release: library.MappingRelease{
			Ref:   "native-series:" + req.RequestID,
			Title: titleName,
			Identities: []library.MappingReleaseIdentity{{
				Namespace: candidate.Provider, State: "known", Value: candidate.ID,
				Source: stored.Observation.Evidence.SourceRef,
			}},
		},
		Observation:      obs,
		ExpectedRevision: req.ExpectedRevision,
		RequestID:        req.RequestID,
	})
}

func (s *Server) SeriesMappingResult(ctx context.Context, titleID, operationID int64, page library.MappingPage) (library.MappingPreview, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.MappingPreview{}, err
	}
	return b.Library.ReadMappingResult(ctx, seriesPrincipal(ctx), titleID, operationID, page)
}

func (s *Server) SeriesMapping(ctx context.Context, titleID, previewID int64, page library.MappingPage) (library.MappingPreview, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.MappingPreview{}, err
	}
	return b.Library.ReadMapping(ctx, seriesPrincipal(ctx), titleID, previewID, page)
}

func (s *Server) ReviewSeriesMapping(ctx context.Context, titleID, previewID, expectedRevision int64, decisions []library.MappingDecisionInput) (library.MappingPreview, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.MappingPreview{}, err
	}
	return b.Library.ReviewMapping(ctx, seriesPrincipal(ctx), titleID, previewID, expectedRevision, decisions)
}

func (s *Server) ApplySeriesMapping(ctx context.Context, titleID, previewID, expectedRevision int64, requestID string) (library.MappingOperation, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.MappingOperation{}, err
	}
	op, err := b.Library.ApplyMapping(ctx, seriesPrincipal(ctx), titleID, previewID, expectedRevision, requestID)
	if err == nil {
		slots, serr := b.Library.TitleSlots(ctx, library.TitleID(titleID))
		if serr != nil {
			if b.Log != nil {
				b.Log.Warn("series wanted projection sync", "reason", "slots_unavailable", "title", titleID)
			}
			return op, serr
		}
		{
			for _, slot := range slots {
				if serr := syncSeriesWanted(ctx, b, titleID, int64(slot.ID)); serr != nil {
					if b.Log != nil {
						b.Log.Warn("series wanted projection sync", "reason", "sync_failed", "title", titleID, "slot", slot.ID)
					}
					return op, serr
				}
			}
		}
		s.publishSeries(ctx, b, titleID)
	}
	return op, err
}

// RefreshSeries runs one admitted source refresh for the established series:
// header admission first, then the decoded catalogue, then the atomic apply.
// A failed fetch records the retained health through the same owner and never
// advances a success checkpoint.
func (s *Server) RefreshSeries(ctx context.Context, titleID int64, expectedRevision *int64) (api.SeriesRefreshResult, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return api.SeriesRefreshResult{}, err
	}
	if b.Metadata == nil {
		return api.SeriesRefreshResult{}, api.NewProblem(503, "recovering")
	}
	stored, err := b.Library.ReadSeriesMetadata(ctx, titleID, time.Now())
	if err != nil {
		return api.SeriesRefreshResult{}, err
	}
	if expectedRevision != nil && *expectedRevision != stored.Health.AuthorityRevision {
		return api.SeriesRefreshResult{}, library.ErrSeriesRefreshStale
	}
	now := time.Now().UTC()
	admission, err := b.Library.AdmitSeriesRefresh(ctx, library.SeriesAdmissionRequest{
		TitleID:               titleID,
		Provider:              stored.Observation.Series.Provider,
		ProviderID:            stored.Observation.Series.ID,
		Order:                 stored.Observation.RequestedOrder,
		SourceRef:             stored.Observation.Evidence.SourceRef,
		ConfigurationRevision: stored.Observation.Evidence.ConfigurationRevision,
		Representation:        stored.Observation.Evidence.Representation,
		Now:                   now,
	})
	if err != nil {
		return api.SeriesRefreshResult{}, err
	}
	obs, err := fetchSeriesObservation(ctx, b.Metadata, admission.Provider, admission.ProviderID, admission.Order)
	if err != nil {
		state := library.SourceUnavailable
		if errors.Is(err, metadata.ErrKeyMissing) || errors.Is(err, metadata.ErrKeyUnreadable) {
			state = library.SourceAuthRequired
		}
		if _, ferr := b.Library.RecordSeriesRefreshFailure(ctx, titleID, stored.Health.AuthorityRevision, state, "upstream_unavailable", now.Add(time.Minute).Unix(), now.Unix()); ferr != nil && b.Log != nil {
			b.Log.Warn("series refresh failure record", "reason", "health_record_failed", "title", titleID)
		}
		return api.SeriesRefreshResult{}, err
	}
	tier := metadata.SeriesRefreshTier(stored.Health.Tier)
	if tier == "" {
		tier = metadata.SeriesTierContinuing
	}
	rightsWindow := time.Duration(0)
	if admission.Provider == "tmdb" {
		// TMDB's documented six-month source window; other providers admit no
		// window here until a source-bound term exists (DEC-005).
		rightsWindow = 180 * 24 * time.Hour
	}
	result, err := b.Library.ApplySeriesRefresh(ctx, library.SeriesRefreshApply{
		Admission:    admission,
		Observation:  obs,
		RightsWindow: rightsWindow,
		Tier:         tier,
		Zone:         installZone(nil),
		Now:          now,
	})
	if err != nil {
		return api.SeriesRefreshResult{}, err
	}
	s.publishSeries(ctx, b, titleID)
	return api.SeriesRefreshResult{
		TitleID: result.TitleID, AuthorityRevision: result.AuthorityRevision,
		ObservationID: result.ObservationID, Health: apiHealthView(result.Health),
		Tier: string(result.Tier), NextDueAt: result.NextDueAt, Partial: result.Partial,
	}, nil
}

func (s *Server) TVDBAccess(ctx context.Context) (metadata.TVDBAccess, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return metadata.TVDBAccess{}, err
	}
	if b.Metadata == nil {
		return metadata.TVDBAccess{}, api.NewProblem(503, "recovering")
	}
	return b.Metadata.TVDBAccess(ctx)
}

func (s *Server) SaveTVDBAccess(ctx context.Context, req api.TVDBAccessRequest) (metadata.TVDBAccess, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return metadata.TVDBAccess{}, err
	}
	if b.Metadata == nil {
		return metadata.TVDBAccess{}, api.NewProblem(503, "recovering")
	}
	current, err := b.Metadata.TVDBAccess(ctx)
	if err != nil {
		return metadata.TVDBAccess{}, err
	}
	// The revision CAS is enforced inside the metadata write transaction
	// (expectedRevision is required; 0 is legitimate only pre-first-PIN).
	if req.ClearPIN {
		return b.Metadata.ClearTVDBPIN(ctx, req.ExpectedRevision)
	}
	if req.PIN != "" {
		return b.Metadata.SaveTVDBPIN(ctx, req.PIN, req.ExpectedRevision)
	}
	// No credential change: the expected revision must still match, or this
	// mode-only save conflicts instead of answering as a silent success.
	if req.ExpectedRevision != current.Revision {
		return metadata.TVDBAccess{}, api.NewProblem(409, "revision_conflict")
	}
	// The requested mode must already hold, or the write is refused
	// explicitly rather than answered as a silent no-op success.
	if req.Mode == "subscriber" && !current.PINConfigured {
		return metadata.TVDBAccess{}, api.NewProblem(422, "validation_failed")
	}
	if req.Mode == "project" && current.PINConfigured {
		return metadata.TVDBAccess{}, api.NewProblem(422, "validation_failed")
	}
	if req.Mode == "project" && !current.ProjectKeyConfigured {
		return metadata.TVDBAccess{}, api.NewProblem(409, "tvdb_project_key_missing")
	}
	return current, nil
}
