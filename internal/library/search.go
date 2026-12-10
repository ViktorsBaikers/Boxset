package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Title and alias search. One normalized term row per title name and per
// visible alias is maintained in the source transaction. A one- or
// two-codepoint query uses the indexed exact/prefix range; a longer query uses
// the literal term index. Manual aliases and active-generation aliases are
// visible; activation rebuilds affected terms, while staging, retired and
// purge writes leave them alone.

// GenerationID names one alias_generation row.
type GenerationID int64

const (
	stateStaging = "staging"
	stateActive  = "active"
	stateRetired = "retired"

	// One title or alias set is bounded, so one source write cannot grow the
	// term set without limit.
	maxAlias         = 128
	maxAliasesPerSet = 128
)

// RenameTitle changes the title's name; the term index follows in the same
// transaction.
func (l *Library) RenameTitle(ctx context.Context, id TitleID, name string) error {
	if err := checkText("name", name, maxName); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE title SET name = ? WHERE id = ?`, name, int64(id))
		return needRow(res, err, fmt.Sprintf("title %d", id))
	})
}

// SetAliases replaces the title's aliases of one set: the manual set when gen
// is nil, else the set of a staging generation, which a search does not see
// until the generation is activated. Duplicates collapse; a set holds at most
// maxAliasesPerSet aliases. A short alias is admitted: the term index answers
// it with the same exact/prefix range as any other term.
func (l *Library) SetAliases(ctx context.Context, id TitleID, gen *GenerationID, aliases []string) error {
	seen := make(map[string]bool, len(aliases))
	var uniq []string
	for _, a := range aliases {
		if len(a) < 1 {
			return invalid("alias", fmt.Sprintf("must be 1-%d bytes", maxAlias))
		}
		if err := checkText("alias", a, maxAlias); err != nil {
			return err
		}
		if !seen[a] {
			seen[a] = true
			uniq = append(uniq, a)
		}
	}
	if len(uniq) > maxAliasesPerSet {
		return invalid("aliases", fmt.Sprintf("must be at most %d per set", maxAliasesPerSet))
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ?`, int64(id)).Scan(&one); err != nil {
			return notFound(err, fmt.Sprintf("title %d", id))
		}
		var genArg any // nil binds NULL: the manual set
		if gen != nil {
			state, _, err := generation(ctx, tx, *gen)
			if err != nil {
				return err
			}
			if state != stateStaging {
				return invalid("generation", "is not staging")
			}
			genArg = int64(*gen)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM title_alias WHERE title_id = ? AND generation_id IS ?`, int64(id), genArg); err != nil {
			return err
		}
		for _, a := range uniq {
			if _, err := tx.ExecContext(ctx, `INSERT INTO title_alias (title_id, generation_id, alias) VALUES (?, ?, ?)`, int64(id), genArg, a); err != nil {
				return err
			}
		}
		return nil
	})
}

// generation returns the state and dataset of a generation, or ErrNotFound.
func generation(ctx context.Context, tx *sql.Tx, id GenerationID) (state, dataset string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT state, dataset FROM alias_generation WHERE id = ?`, int64(id)).Scan(&state, &dataset)
	return state, dataset, notFound(err, fmt.Sprintf("alias generation %d", id))
}

// StageGeneration opens a new staging generation of dataset.
func (l *Library) StageGeneration(ctx context.Context, dataset string) (GenerationID, error) {
	if err := checkText("dataset", dataset, maxText); err != nil {
		return 0, err
	}
	var id GenerationID
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO alias_generation (dataset, state) VALUES (?, 'staging')`, dataset)
		if err != nil {
			return err
		}
		n, err := res.LastInsertId()
		id = GenerationID(n)
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// ActivateGeneration makes a staging generation the active one of its dataset
// and retires the one it replaces, in one transaction: a search sees either
// the old set or the new one. The retire and the required job that deletes the
// retired generation's aliases commit together, so a crash leaves both or
// neither; a dataset with no active generation enqueues nothing. The state
// changes rebuild the retiring and activated generations' title terms.
func (l *Library) ActivateGeneration(ctx context.Context, id GenerationID) error {
	return l.db.Write(ctx, func(tx *sql.Tx) error { return activateGeneration(ctx, tx, id) })
}

// activateGeneration is the activation inside the caller's write transaction, so
// a proof can hold the process at the commit that carries the domain change and
// its intent.
func activateGeneration(ctx context.Context, tx *sql.Tx, id GenerationID) error {
	state, dataset, err := generation(ctx, tx, id)
	if err != nil {
		return err
	}
	if state != stateStaging {
		return invalid("generation", "is not staging")
	}
	// The row this transaction is about to retire is read before the UPDATE
	// that retires it.
	var retiring sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM alias_generation WHERE dataset = ? AND state = 'active'`, dataset).Scan(&retiring); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE alias_generation SET state = 'retired' WHERE dataset = ? AND state = 'active'`, dataset); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE alias_generation SET state = 'active' WHERE id = ?`, int64(id)); err != nil {
		return err
	}
	if !retiring.Valid {
		return nil
	}
	_, _, err = store.EnqueueJob(ctx, tx, purgeIntent(GenerationID(retiring.Int64), time.Now().Unix()))
	return err
}

// purgeIntent is the required alias.purge job of one retired generation: one
// open job and one live attempt per generation, with five bounded attempts.
func purgeIntent(g GenerationID, now int64) store.JobIntent {
	generation := strconv.FormatInt(int64(g), 10)
	return store.JobIntent{
		Kind:           "alias.purge",
		Class:          store.JobRequired,
		Lane:           store.JobBackground,
		DedupeKey:      "alias-generation:" + generation,
		ConcurrencyKey: "alias-generation:" + generation,
		Params:         map[string]string{"generation": generation},
		MaxAttempts:    5,
		DueAt:          now,
	}
}

// PurgeGeneration deletes up to batch aliases of a generation that is not
// active and returns how many remain, read from the count the schema keeps
// with the aliases, so a batch never scans what is left. A staging generation
// is retired first, so it takes no more aliases. Retired aliases are never
// visible, so every batch leaves the search answer as it was.
func (l *Library) PurgeGeneration(ctx context.Context, id GenerationID, batch int) (remaining int, err error) {
	if batch < 1 {
		return 0, invalid("batch", "must be at least 1")
	}
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		state, _, err := generation(ctx, tx, id)
		if err != nil {
			return err
		}
		if state == stateActive {
			return invalid("generation", "is active")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alias_generation SET state = 'retired' WHERE id = ?`, int64(id)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM title_alias WHERE id IN
			(SELECT id FROM title_alias WHERE generation_id = ? ORDER BY id LIMIT ?)`, int64(id), batch); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT alias_count FROM alias_generation WHERE id = ?`, int64(id)).Scan(&remaining)
	})
	if err != nil {
		return 0, err
	}
	return remaining, nil
}

// Search returns the ids, ascending and at most limit, of the titles whose
// normalized name or visible alias contains term. A one- or two-codepoint term
// is an exact/prefix range over the indexed terms; a longer term is a literal
// phrase over the same per-term index. Query syntax in the term is matched as
// text: the term is one quoted phrase. Input must be valid UTF-8 without NUL or
// U+0001, nonempty after the search transform, and at most 128 bytes.
func (l *Library) Search(ctx context.Context, term string, limit int) ([]TitleID, error) {
	normalized, err := searchtext.NormalizeQuery(term)
	if err != nil {
		return nil, invalid("term", "must be 1-128 bytes of searchable text")
	}
	if limit < 1 {
		return nil, invalid("limit", "must be at least 1")
	}
	var out []TitleID
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = searchIDs(ctx, tx, normalized, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The query control seam: a benchqueryslow build declares this method on
	// *Library; an ordinary build declares none and pays one interface check.
	if d, ok := any(l).(interface{ benchQueryDelay(context.Context) error }); ok {
		if err := d.benchQueryDelay(ctx); err != nil {
			return nil, err
		}
	}
	return out, nil
}
