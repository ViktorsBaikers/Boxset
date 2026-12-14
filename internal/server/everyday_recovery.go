package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// CorrectEveryday charges one supported recheck_root attempt for the
// exact operation after a current library:manage recheck inside the
// writer transaction. Only the affected operation's ledger key is
// charged; sibling operations and accepted work are untouched.
func (s *Server) CorrectEveryday(ctx context.Context, actor auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayCorrectionResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayCorrectionResult
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var err2 error
		out, err2 = library.CorrectEveryday(ctx, tx, req, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.EverydayCorrectionResult{}, err
	}
	return out, nil
}

// EverydayCorrection inspects one exact operation's committed
// recovery attempts under current library:manage authority.
func (s *Server) EverydayCorrection(ctx context.Context, actor auth.Actor, namespace string, operationID, correctionID int64) (library.EverydayCorrectionInspection, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayCorrectionInspection{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayCorrectionInspection
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var err2 error
		out, err2 = library.ReadEverydayCorrection(ctx, tx, namespace, operationID, correctionID)
		return err2
	})
	if err != nil {
		return library.EverydayCorrectionInspection{}, err
	}
	return out, nil
}
