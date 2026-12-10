package auth

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// testAuthority denies automation rechecks: snapshot fakes grant no standing
// slot authority. The production Server delegate is the only real checker.
func (a testAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, AutomationSlotRef, ExecutionBinding, time.Time) error {
	return ErrAutomationUnavailable
}

func TestCurrentAuthorityRevisionSources(t *testing.T) {
	ctx := context.Background()

	t.Run("persistent subject is stable across credentials", func(t *testing.T) {
		s := sessionFixture(t, "owner")
		cookie, _, _, err := s.Login(ctx, "owner", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		_, token, err := s.Keys().Create(ctx, "owner", "automation", "read")
		if err != nil {
			t.Fatal(err)
		}
		key, err := s.Keys().Authenticate(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		cookiePrincipal, err := SessionPrincipal(cookie)
		if err != nil {
			t.Fatal(err)
		}
		keyPrincipal, err := SessionPrincipal(key)
		if err != nil {
			t.Fatal(err)
		}
		fromCookie, err := PersistentSubjectFor(cookiePrincipal)
		if err != nil {
			t.Fatal(err)
		}
		fromKey, err := PersistentSubjectFor(keyPrincipal)
		if err != nil {
			t.Fatal(err)
		}
		if fromCookie != fromKey || fromCookie.Kind != SubjectUser || fromCookie.UserID != cookie.User.ID {
			t.Fatalf("same user across credentials = %+v and %+v", fromCookie, fromKey)
		}
		if err := ValidatePersistentSubject(cookie.InstallationID, fromCookie); err != nil {
			t.Fatalf("valid subject rejected: %v", err)
		}
		forged := fromCookie
		forged.Key = PersistentSubjectKey(strings.Repeat("0", 64))
		if err := ValidatePersistentSubject(cookie.InstallationID, forged); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("forged subject = %v, want ErrSessionInvalid", err)
		}
		if err := ValidatePersistentSubject("ffffffffffff", fromCookie); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("another installation accepted the subject: %v", err)
		}

		// The mutable dimensions a live session carries are not part of the key.
		mutated := cookie
		mutated.User.Revision = 7
		mutated.CredentialRevision = 9
		mutated.PermissionRevision = 8
		mutated.IdentityConfigRevision = 6
		mutated.RestoreEpoch = 3
		mutatedPrincipal, err := SessionPrincipal(mutated)
		if err != nil {
			t.Fatal(err)
		}
		fromMutated, err := PersistentSubjectFor(mutatedPrincipal)
		if err != nil {
			t.Fatal(err)
		}
		if fromMutated.Key != fromCookie.Key {
			t.Fatalf("a credential revision, user revision or restore epoch moved the persistent key: %q and %q", fromMutated.Key, fromCookie.Key)
		}
		otherInstall := Principal{installation: "ffffffffffff", userID: cookie.User.ID, credential: "cookie", confirmed: true}
		otherSubject, err := PersistentSubjectFor(otherInstall)
		if err != nil {
			t.Fatal(err)
		}
		if otherSubject.Key == fromCookie.Key {
			t.Fatal("two installations share a persistent key")
		}
	})

	t.Run("persistent subject survives edits, epoch and reopen", func(t *testing.T) {
		dir := t.TempDir()
		db := openStore(t, dir)
		setup := NewSetup(db, NewHasher(), dir)
		if _, err := setup.Arm(ctx, "synthetic-persistent-setup"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Create(ctx, Verifier("synthetic-persistent-setup"), "stable", "correct horse battery"); err != nil {
			t.Fatal(err)
		}
		sessions := setup.Sessions()
		first, _, _, err := sessions.Login(ctx, "stable", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		firstPrincipal, err := SessionPrincipal(first)
		if err != nil {
			t.Fatal(err)
		}
		before, err := PersistentSubjectFor(firstPrincipal)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "UPDATE user SET role = 'member', revision = revision + 1"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE session SET revision = revision + 1"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE installation SET restore_epoch = restore_epoch + 1")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		fresh, _, _, err := NewSetup(reopened, NewHasher(), dir).Sessions().Login(ctx, "stable", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		freshPrincipal, err := SessionPrincipal(fresh)
		if err != nil {
			t.Fatal(err)
		}
		after, err := PersistentSubjectFor(freshPrincipal)
		if err != nil {
			t.Fatal(err)
		}
		if after.Key != before.Key || after.Kind != before.Kind || after.UserID != before.UserID {
			t.Fatalf("a fresh login after edits and reopen changed the subject: %+v and %+v", before, after)
		}
	})

	t.Run("adjacent full int64 users and bypass partition", func(t *testing.T) {
		const installation = "0123456789ab"
		first := Principal{installation: installation, userID: 9007199254740992, userRevision: 1, credential: "cookie", confirmed: true}
		second := Principal{installation: installation, userID: 9007199254740993, userRevision: 1, credential: "cookie", confirmed: true}
		a, err := PersistentSubjectFor(first)
		if err != nil {
			t.Fatal(err)
		}
		b, err := PersistentSubjectFor(second)
		if err != nil {
			t.Fatal(err)
		}
		if a.Key == b.Key || a.UserID != first.userID || b.UserID != second.userID {
			t.Fatalf("adjacent users share a subject: %+v %+v", a, b)
		}
		bypass := Principal{installation: installation, credential: CredentialLocalBypass, confirmed: true}
		partition, err := PersistentSubjectFor(bypass)
		if err != nil {
			t.Fatal(err)
		}
		if partition.Kind != SubjectLocalBypass || partition.UserID != 0 || partition.BypassScopeDigest == "" ||
			validationErr(installation, partition) != nil {
			t.Fatalf("bypass partition = %+v", partition)
		}
		if partition.Key == a.Key {
			t.Fatal("user and bypass share a persistent key")
		}
		if _, err := PersistentSubjectFor(Principal{installation: installation, credential: "cookie"}); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("unconfirmed principal = %v, want ErrSessionInvalid", err)
		}
		if _, err := PersistentSubjectFor(Principal{Rights: []string{RightStatusRead}}); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("rights-only principal = %v, want ErrSessionInvalid", err)
		}
	})

	t.Run("permission key changes with current identity only", func(t *testing.T) {
		base := PermissionIdentity{
			InstallID:              "0123456789ab",
			RestoreEpoch:           1,
			Subject:                PermissionSubject{Kind: "user", UserID: 9007199254740992, UserRevision: 1},
			CredentialKind:         "cookie",
			CredentialRevision:     1,
			PermissionRevision:     1,
			IdentityConfigRevision: 1,
			PolicyVersion:          policyVersion,
			EffectiveRights:        []string{RightStatusRead, RightLibraryRead},
			Representations:        []RepresentationScope{{Projection: "session", ScopeDigest: strings.Repeat("a", 64)}},
		}
		key, err := PermissionKey(base)
		if err != nil || len(key) != 64 {
			t.Fatalf("base key = %q, %v", key, err)
		}
		same, err := PermissionKey(base)
		if err != nil || same != key {
			t.Fatalf("same identity = %q, %v", same, err)
		}
		adjacent := base
		adjacent.Subject.UserID = 9007199254740993
		if other, err := PermissionKey(adjacent); err != nil || other == key {
			t.Fatalf("adjacent id did not change the key: %q, %v", other, err)
		}
		changedRevision := base
		changedRevision.CredentialRevision = 2
		if other, err := PermissionKey(changedRevision); err != nil || other == key {
			t.Fatalf("credential revision did not change the key: %q, %v", other, err)
		}
		changedRights := base
		changedRights.EffectiveRights = []string{RightStatusRead}
		if other, err := PermissionKey(changedRights); err != nil || other == key {
			t.Fatalf("rights did not change the key: %q, %v", other, err)
		}
		malformed := base
		malformed.Subject.UserID = 0
		if _, err := PermissionKey(malformed); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("malformed subject = %v, want ErrSessionInvalid", err)
		}
	})

	t.Run("current configuration component revisions", func(t *testing.T) {
		db := openStore(t, t.TempDir())
		reconcile := func(cfg BypassConfig) (BypassConfig, error) {
			t.Helper()
			var out BypassConfig
			err := db.Write(ctx, func(tx *sql.Tx) error {
				var err error
				out, err = ReconcileCurrentConfiguration(ctx, tx, cfg)
				return err
			})
			return out, err
		}
		first, err := reconcile(BypassConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if first.Revision != 1 || first.PermissionRevision != 1 || first.IdentityConfigRevision != 1 || len(first.ValidatedConfigDigest) != 64 {
			t.Fatalf("first reconciliation = %+v", first)
		}
		unchanged, err := reconcile(BypassConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if unchanged.Revision != 1 || unchanged.PermissionRevision != 1 || unchanged.IdentityConfigRevision != 1 || unchanged.ValidatedConfigDigest != first.ValidatedConfigDigest {
			t.Fatalf("unchanged restart advanced revisions: %+v", unchanged)
		}
		bypassCfg := BypassConfig{LocalBypass: parsePrefixes("127.0.0.1/32")}
		bypass, err := reconcile(bypassCfg)
		if err != nil {
			t.Fatal(err)
		}
		if bypass.Revision != 2 || bypass.PermissionRevision != 1 || bypass.IdentityConfigRevision != 1 || bypass.ValidatedConfigDigest == first.ValidatedConfigDigest {
			t.Fatalf("bypass-only change = %+v, want only the bypass component advanced", bypass)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE auth_current_config SET permission_config_digest = ?", strings.Repeat("a", 64))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		permission, err := reconcile(bypassCfg)
		if err != nil {
			t.Fatal(err)
		}
		if permission.PermissionRevision != 2 || permission.IdentityConfigRevision != 1 || permission.Revision != 2 {
			t.Fatalf("permission change = %+v, want only the permission component advanced", permission)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE auth_current_config SET identity_config_digest = ?", strings.Repeat("b", 64))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		identity, err := reconcile(bypassCfg)
		if err != nil {
			t.Fatal(err)
		}
		if identity.IdentityConfigRevision != 2 || identity.PermissionRevision != 2 || identity.Revision != 2 {
			t.Fatalf("identity change = %+v, want only the identity component advanced", identity)
		}

		overflowDB := openStore(t, t.TempDir())
		if err := overflowDB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE auth_current_config SET permission_revision = ?, identity_config_revision = ?, bypass_revision = ?", int64(^uint64(0)>>1), int64(^uint64(0)>>1), int64(^uint64(0)>>1))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := overflowDB.Write(ctx, func(tx *sql.Tx) error {
			_, err := ReconcileCurrentConfiguration(ctx, tx, bypassCfg)
			return err
		}); !errors.Is(err, ErrConfigOverflow) {
			t.Fatalf("overflowing revision = %v, want ErrConfigOverflow", err)
		}

		conflictDB := openStore(t, t.TempDir())
		if err := conflictDB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "CREATE TRIGGER ignore_auth_config_update BEFORE UPDATE ON auth_current_config BEGIN SELECT RAISE(IGNORE); END")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := conflictDB.Write(ctx, func(tx *sql.Tx) error {
			_, err := ReconcileCurrentConfiguration(ctx, tx, bypassCfg)
			return err
		}); !errors.Is(err, ErrConfigConflict) {
			t.Fatalf("lost update = %v, want ErrConfigConflict", err)
		}
	})
}

func validationErr(installation string, subject PersistentSubject) error {
	return ValidatePersistentSubject(installation, subject)
}

// TestSourceCopyJournalConsumer proves the auth owner reads the typed source-copy
// journal only as an install-owned record: the legacy restore/auth callback never
// receives it.
func TestSourceCopyJournalConsumer(t *testing.T) {
	record := install.Recovery{Kind: install.JournalKindSourceCopy, SourceCopy: &install.SourceCopyRecovery{
		OperationID: "op-auth", Phase: install.SourceCopyPhaseClassify, BoundaryID: "movie001.source_copy.classification",
	}}
	kind, err := install.Dispatch(record)
	if err != nil || kind != install.JournalKindSourceCopy {
		t.Fatalf("auth journal dispatch = %q, %v", kind, err)
	}
}

// slotAuthority is the auth test's current delegate. It proves the additive
// owner row exists and is active in the caller's transaction; the concrete
// Server/Library delegate is exercised in the server package.
type slotAuthority struct{ deny bool }

func (slotAuthority) CurrentBypass() (BypassConfig, bool) { return BypassConfig{}, false }

func (a slotAuthority) RecheckSlotAutomation(ctx context.Context, tx *sql.Tx, ref AutomationSlotRef, binding ExecutionBinding, now time.Time) error {
	if a.deny {
		return ErrAutomationDenied
	}
	if binding.OperationKind != "search" || binding.ResourceKind != "indexer.search_campaign" ||
		binding.OperationID != binding.ResourceID {
		return ErrAutomationDenied
	}
	var n int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM auth_automation_slot
		WHERE title_id = ? AND slot_id = ? AND scope_namespace = ? AND scope_id = ?
			AND scope_revision = ? AND restore_epoch = ? AND state = 'active'`,
		ref.TitleID, ref.SlotID, ref.ScopeNamespace, ref.ScopeID, ref.ScopeRevision, ref.RestoreEpoch).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return ErrAutomationDenied
	}
	return nil
}

// TestExecutionAuthority proves the additive automation owner: capture is
// idempotent for one accepted scope, a new scope revokes the old head, and a
// revoked, expired, foreign-epoch or wrong-binding owner denies.
func TestExecutionAuthority(t *testing.T) {
	t.Run("SlotAutomation", func(t *testing.T) {
		ctx := t.Context()
		db := openStore(t, t.TempDir())
		now := time.Unix(1_700_000_000, 0)
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:77', 'series', 'Auth Follow')`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var epoch int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch)
		}); err != nil {
			t.Fatal(err)
		}
		ref := AutomationSlotRef{ScopeNamespace: AutomationScopeNamespace, ScopeID: 5, ScopeRevision: 1, TitleID: 1, SlotID: 10, RestoreEpoch: epoch}
		binding := ExecutionBinding{
			OperationKind: "search", OperationID: 42, ResourceKind: "indexer.search_campaign", ResourceID: 42,
			PayloadSHA256: strings.Repeat("a", 64), BindingSHA256: strings.Repeat("b", 64),
		}
		var first ExecutionID
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			id, err := CaptureAutomationExecution(ctx, tx, ref, binding, now, slotAuthority{})
			first = id
			return err
		}); err != nil || first <= 0 {
			t.Fatalf("capture = %d, %v", first, err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			again, err := CaptureAutomationExecution(ctx, tx, ref, binding, now, slotAuthority{})
			if err != nil {
				return err
			}
			if again != first {
				t.Fatalf("duplicate capture = %d, want %d", again, first)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		next := ref
		next.ScopeRevision = 2
		var second ExecutionID
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			id, err := CaptureAutomationExecution(ctx, tx, next, binding, now, slotAuthority{})
			second = id
			return err
		}); err != nil || second <= first {
			t.Fatalf("new scope capture = %d, %v", second, err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var active, revoked int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_automation_slot WHERE state = 'active'`).Scan(&active); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_automation_slot WHERE state = 'revoked'`).Scan(&revoked); err != nil {
				return err
			}
			if active != 1 || revoked != 1 {
				t.Fatalf("automation rows: active=%d revoked=%d, want 1/1", active, revoked)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, first, binding, now, slotAuthority{})
		}); !errors.Is(err, ErrAutomationStale) {
			t.Fatalf("revoked recheck = %v, want stale", err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, second, binding, now, slotAuthority{})
		}); err != nil {
			t.Fatalf("current recheck: %v", err)
		}
		wrong := binding
		wrong.OperationKind = "grab"
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, second, wrong, now, slotAuthority{})
		}); !errors.Is(err, ErrAutomationDenied) {
			t.Fatalf("wrong binding = %v, want denied", err)
		}
		if _, err := CaptureAutomationExecution(ctx, nil, ref, binding, now, slotAuthority{}); !errors.Is(err, ErrAutomationUnavailable) {
			t.Fatalf("nil transaction = %v, want unavailable", err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := CaptureAutomationExecution(ctx, tx, ref, binding, now, nil)
			return err
		}); !errors.Is(err, ErrAutomationUnavailable) {
			t.Fatalf("missing delegate = %v, want unavailable", err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE auth_automation_slot SET created_at = ?, expires_at = ? WHERE state = 'active'`, now.Unix()-100, now.Unix()-1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, second, binding, now, slotAuthority{})
		}); !errors.Is(err, ErrAutomationStale) {
			t.Fatalf("expired recheck = %v, want stale", err)
		}
		// An expired head is revoked and replaced without tripping the
		// one-active-owner unique index.
		var third ExecutionID
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			id, err := CaptureAutomationExecution(ctx, tx, next, binding, now, slotAuthority{})
			third = id
			return err
		}); err != nil || third <= second {
			t.Fatalf("expired-head capture = %d, %v", third, err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var active int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_automation_slot WHERE state = 'active'`).Scan(&active); err != nil {
				return err
			}
			if active != 1 {
				t.Fatalf("active owners after expired capture = %d, want 1", active)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// A refusing current policy rolls the new head back, leaving the prior
		// owner and no partial row.
		denied := next
		denied.ScopeRevision = 3
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := CaptureAutomationExecution(ctx, tx, denied, binding, now, slotAuthority{deny: true})
			return err
		}); !errors.Is(err, ErrAutomationDenied) {
			t.Fatalf("denied capture = %v, want denied", err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var active, scoped int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_automation_slot WHERE state = 'active'`).Scan(&active); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_automation_slot WHERE scope_revision = 3`).Scan(&scoped); err != nil {
				return err
			}
			if active != 1 || scoped != 0 {
				t.Fatalf("denied capture left active=%d scoped=%d", active, scoped)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// A foreign auth_execution row with the same numeric ID is a different
		// namespace and cannot satisfy or disturb the automation owner.
		var installation string
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
		}); err != nil {
			t.Fatal(err)
		}
		key := strings.Repeat("c", 64)
		digest := strings.Repeat("d", 64)
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
				(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				 subject_kind, subject_key, subject_user_id, credential_kind, credential_revision,
				 permission_revision, identity_config_revision, restore_epoch, accepted_rights,
				 payload_sha256, binding_sha256, expires_at, created_at)
				VALUES (?, ?, 'user_execution', 'client_remove', 1, 'client_item', 1, 'user', ?, 7,
				 'key', 1, 2, 3, ?, '["library:manage"]', ?, ?, 99, 1)`,
				int64(third), installation, key, epoch, digest, digest)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, third, binding, now, slotAuthority{})
		}); err != nil {
			t.Fatalf("equal-numeric foreign auth row disturbed automation: %v", err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return RevokeAutomationExecution(ctx, tx, third, now)
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return RecheckAutomationExecution(ctx, tx, third, binding, now, slotAuthority{})
		}); !errors.Is(err, ErrAutomationStale) {
			t.Fatalf("revoked recheck = %v, want stale", err)
		}
	})
}
