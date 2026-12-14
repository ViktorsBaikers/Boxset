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

// CorrectEverydayMatching charges one evidence-corrected matching or
// probe attempt for the exact operation after a current
// library:manage recheck inside the writer transaction. Only that
// operation's identity/probe ledger key is charged; siblings are
// untouched and no probe runs here.
func (s *Server) CorrectEverydayMatching(ctx context.Context, actor auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error) {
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
		out, err2 = library.CorrectEverydayMatching(ctx, tx, req, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.EverydayCorrectionResult{}, err
	}
	return out, nil
}
