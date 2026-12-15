package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// RestorePreview is the getRestorePreview service: current private-read
// authority first, then the install owner's read-only classification of the
// candidate copy. The preview writes nothing — no pin, no staging, no
// journal change — and the restore itself stays the stopped local command
// (`boxset restore --from FILE`), never an HTTP replacement. Key presence
// is checked through the secret owner without key material leaving it.
func (s *Server) RestorePreview(ctx context.Context, token string) (api.RestorePreview, error) {
	b, err := s.backupBackend()
	if err != nil {
		return api.RestorePreview{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.RestorePreview{}, api.ErrBackupForbidden
	}
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrBackupForbidden
		}
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return api.RestorePreview{}, api.ErrBackupForbidden
		}
		return api.RestorePreview{}, authErr
	}
	keys := secret.New(b.DB, b.DataDir)
	preview, err := install.PreviewRestore(ctx, install.Layout{Dir: b.DataDir}, token, func(id string) bool {
		key, err := keys.ReadKey(id)
		for i := range key {
			key[i] = 0
		}
		return err == nil
	})
	if err != nil {
		return api.RestorePreview{}, err
	}
	out := api.RestorePreview{State: preview.State, ReasonCode: preview.ReasonCode}
	if preview.Token != "" {
		out.ID = preview.Token
		out.Class = preview.Class
		out.SHA256 = preview.SHA256
		out.Validation = preview.Validation
		if preview.SchemaVersion > 0 {
			out.SchemaVersion = strconv.FormatInt(preview.SchemaVersion, 10)
		}
		if preview.SizeBytes > 0 {
			out.SizeBytes = strconv.FormatInt(preview.SizeBytes, 10)
		}
	}
	return out, nil
}
