package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// BackupRecovery is the key-recovery projection an authorized reader sees:
// whether the keys the database's records need are present and matching,
// stated separately from the database and media contents. KeyIncluded is
// always false here: there is no raw-key HTTP path in either direction.
// Recovery itself is the stopped local command; this projection only
// guides it, through the existing protected key import and credential
// re-entry, and never regenerates a key over existing ciphertext.
type BackupRecovery struct {
	KeyState         string `json:"keyState" enum:"unknown,available,missing,mismatch"`
	DatabaseIncluded bool   `json:"databaseIncluded"`
	MediaIncluded    bool   `json:"mediaIncluded"`
	KeyIncluded      bool   `json:"keyIncluded"`
	Guidance         string `json:"guidance" enum:"none,key_import,secret_reenter,create_include_key_bundle"`
	ReasonCode       string `json:"reasonCode,omitempty" pattern:"^[a-z_]{1,64}$"`
}

// BackupRecoveryService is the key-recovery guidance capability. A
// composition without it answers recovering, never a fabricated state.
type BackupRecoveryService interface {
	BackupRecovery(ctx context.Context) (BackupRecovery, error)
}

type backupRecoveryOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         BackupRecovery
}

func (h *handlers) getBackupRecovery(ctx context.Context, _ *struct{}) (*backupRecoveryOutput, error) {
	svc, ok := h.svc.(BackupRecoveryService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	recovery, err := svc.BackupRecovery(ctx)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &backupRecoveryOutput{CacheControl: "private, no-cache", Body: recovery}, nil
}

func backupRecoveryOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getBackupRecovery", Method: http.MethodGet, Path: Prefix + "/system/backup-recovery", Summary: "Read encryption-key recovery guidance; never carries key material", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getBackupRecovery) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
	}
}
