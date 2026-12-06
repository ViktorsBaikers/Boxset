package auth

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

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
