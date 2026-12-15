package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence/sqlcgen"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
)

// ReadinessStore is the port.ReadinessStore (item states, dismissals and the check queue) and the
// port.ReviewActivityReader over the repository_readiness* tables. Everything another request or
// replica may need lives in these rows (ADR-0012); every write converges to a target state and
// reports whether it changed anything (ADR-0011).
type ReadinessStore struct {
	db *sql.DB
	q  *sqlcgen.Queries
}

var (
	_ port.ReadinessStore       = (*ReadinessStore)(nil)
	_ port.ReviewActivityReader = (*ReadinessStore)(nil)
)

// NewReadinessStore builds the store over db (Postgres, or SQLite in tests).
func NewReadinessStore(db *sql.DB) *ReadinessStore {
	return &ReadinessStore{db: db, q: sqlcgen.New(db)}
}

// dbTime is a time as the database keeps it: UTC, and cut to the microseconds Postgres stores, so
// a value written here compares equal to the one read back (the claim check relies on it).
func dbTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// nullTime maps the zero time to NULL.
func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: dbTime(t), Valid: !t.IsZero()}
}

// timeOrZero maps NULL back to the zero time, and anything else to UTC.
func timeOrZero(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

// inList builds "$1,$2,..." and its arguments for an IN (...) over ids, as ListReviews does.
func inList(ids []uint64) (string, []any) {
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = int64(id)
	}
	return strings.Join(placeholders, ","), args
}

// SaveReadinessItems upserts the item states in one transaction and returns the changes ordered by
// key. A new item is a change with From ""; a moved state is changed by compare-and-set, so two
// replicas saving the same finding announce it once. A moved evidence path alone is stored but is
// not a change.
func (s *ReadinessStore) SaveReadinessItems(ctx context.Context, repositoryID uint64, items []entity.ReadinessItem) ([]entity.ReadinessChange, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	if len(items) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)

	stored, err := q.ListReadinessItemsOfRepository(ctx, int64(repositoryID))
	if err != nil {
		return nil, err
	}
	previous := make(map[string]sqlcgen.ListReadinessItemsOfRepositoryRow, len(stored))
	for _, row := range stored {
		previous[row.ItemKey] = row
	}
	ordered := append([]entity.ReadinessItem(nil), items...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Key < ordered[j].Key })

	now := dbTime(time.Now())
	var changes []entity.ReadinessChange
	for _, item := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}
		key, state := string(item.Key), string(item.State)
		prev, seen := previous[key]
		var moved int64
		switch {
		case !seen:
			moved, err = q.InsertReadinessItem(ctx, sqlcgen.InsertReadinessItemParams{
				RepositoryID: int64(repositoryID), ItemKey: key, State: state, EvidencePath: item.EvidencePath, UpdatedAt: now,
			})
		case prev.State != state:
			moved, err = q.ChangeReadinessItemState(ctx, sqlcgen.ChangeReadinessItemStateParams{
				State: state, EvidencePath: item.EvidencePath, UpdatedAt: now,
				RepositoryID: int64(repositoryID), ItemKey: key, PreviousState: prev.State,
			})
		default:
			err = q.SetReadinessItemEvidence(ctx, sqlcgen.SetReadinessItemEvidenceParams{
				RepositoryID: int64(repositoryID), ItemKey: key, EvidencePath: item.EvidencePath, UpdatedAt: now,
			})
		}
		if err != nil {
			return nil, err
		}
		if moved > 0 {
			changes = append(changes, entity.ReadinessChange{
				Key: item.Key, From: entity.ReadinessState(prev.State), To: item.State, EvidencePath: item.EvidencePath,
			})
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return changes, nil
}

// ListReadinessItems returns the stored items of the given repositories, keyed by repository id and
// ordered by key inside each; a repository with none stored is absent.
func (s *ReadinessStore) ListReadinessItems(ctx context.Context, repositoryIDs []uint64) (map[uint64][]entity.ReadinessItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	out := make(map[uint64][]entity.ReadinessItem, len(repositoryIDs))
	if len(repositoryIDs) == 0 {
		return out, nil
	}
	in, args := inList(repositoryIDs)
	rows, err := s.db.QueryContext(ctx, `SELECT repository_id, item_key, state, evidence_path
FROM repository_readiness WHERE repository_id IN (`+in+`) ORDER BY repository_id, item_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var repoID int64
		var key, state, path string
		if err := rows.Scan(&repoID, &key, &state, &path); err != nil {
			return nil, err
		}
		out[uint64(repoID)] = append(out[uint64(repoID)], entity.ReadinessItem{
			Key: entity.ReadinessItemKey(key), State: entity.ReadinessState(state), EvidencePath: path,
		})
	}
	return out, rows.Err()
}

// DismissReadinessItem stores the dismissal unless the item is already dismissed (the first one is
// kept) and reports whether it was new. A zero DismissedByUserID is stored as NULL.
func (s *ReadinessStore) DismissReadinessItem(ctx context.Context, d entity.ReadinessDismissal) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	n, err := s.q.InsertReadinessDismissal(ctx, sqlcgen.InsertReadinessDismissalParams{
		RepositoryID: int64(d.RepositoryID), ItemKey: string(d.ItemKey),
		DismissedByUserID: sql.NullInt64{Int64: int64(d.DismissedByUserID), Valid: d.DismissedByUserID != 0},
		DismissedByLogin:  d.DismissedByLogin, DismissedAt: dbTime(d.DismissedAt),
	})
	return n > 0, err
}

// RestoreReadinessItem removes a dismissal and reports whether there was one.
func (s *ReadinessStore) RestoreReadinessItem(ctx context.Context, repositoryID uint64, key entity.ReadinessItemKey) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	n, err := s.q.DeleteReadinessDismissal(ctx, sqlcgen.DeleteReadinessDismissalParams{
		RepositoryID: int64(repositoryID), ItemKey: string(key),
	})
	return n > 0, err
}

// ListReadinessDismissals returns the dismissals of the given repositories, keyed by repository id,
// ordered by item key; a repository without any is absent.
func (s *ReadinessStore) ListReadinessDismissals(ctx context.Context, repositoryIDs []uint64) (map[uint64][]entity.ReadinessDismissal, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	out := make(map[uint64][]entity.ReadinessDismissal, len(repositoryIDs))
	if len(repositoryIDs) == 0 {
		return out, nil
	}
	in, args := inList(repositoryIDs)
	rows, err := s.db.QueryContext(ctx, `SELECT repository_id, item_key, dismissed_by_user_id, dismissed_by_login, dismissed_at
FROM repository_readiness_dismissals WHERE repository_id IN (`+in+`) ORDER BY repository_id, item_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var repoID int64
		var key, login string
		var userID sql.NullInt64
		var at time.Time
		if err := rows.Scan(&repoID, &key, &userID, &login, &at); err != nil {
			return nil, err
		}
		out[uint64(repoID)] = append(out[uint64(repoID)], entity.ReadinessDismissal{
			RepositoryID: uint64(repoID), ItemKey: entity.ReadinessItemKey(key),
			DismissedByUserID: uint64(userID.Int64), DismissedByLogin: login, DismissedAt: at.UTC(),
		})
	}
	return out, rows.Err()
}

// EnqueueReadinessCheck makes the check pending and records who asked, and reports whether the
// status changed. A check that is already pending only takes a non-empty trigger; one that is being
// run is left alone unless its claim is older than staleBefore.
func (s *ReadinessStore) EnqueueReadinessCheck(ctx context.Context, repositoryID uint64, triggerLogin string, staleBefore time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	n, err := s.q.EnqueueReadinessCheck(ctx, sqlcgen.EnqueueReadinessCheckParams{
		RepositoryID: int64(repositoryID), TriggerLogin: triggerLogin, StaleBefore: nullTime(staleBefore),
	})
	if err != nil {
		return false, err
	}
	if n == 0 && triggerLogin != "" {
		err = s.q.ReplaceReadinessCheckTrigger(ctx, sqlcgen.ReplaceReadinessCheckTriggerParams{
			RepositoryID: int64(repositoryID), TriggerLogin: triggerLogin,
		})
	}
	return n > 0, err
}

// EnqueueMissingReadinessChecks gives each existing repository that has no queue row a pending one
// and returns the ids it queued, in the order given.
func (s *ReadinessStore) EnqueueMissingReadinessChecks(ctx context.Context, repositoryIDs []uint64) ([]uint64, error) {
	var queued []uint64
	for _, id := range repositoryIDs {
		if err := ctx.Err(); err != nil {
			return queued, context.Cause(ctx)
		}
		n, err := s.q.InsertMissingReadinessCheck(ctx, int64(id))
		if err != nil {
			return queued, err
		}
		if n > 0 {
			queued = append(queued, id)
		}
	}
	return queued, nil
}

func toReadinessCheck(row sqlcgen.RepositoryReadinessCheck) entity.ReadinessCheck {
	return entity.ReadinessCheck{
		RepositoryID: uint64(row.RepositoryID), Status: entity.ReadinessCheckStatus(row.Status), Attempts: int(row.Attempts),
		ClaimedAt: timeOrZero(row.ClaimedAt), FinishedAt: timeOrZero(row.FinishedAt), CheckedSHA: row.CheckedSha,
		ProtectionCheckedAt: timeOrZero(row.ProtectionCheckedAt), ErrorCode: row.ErrorCode, TriggerLogin: row.TriggerLogin,
	}
}

// ClaimReadinessChecks moves up to limit pending checks (and checking ones claimed before
// staleBefore) to checking and returns them.
//
// Why compare-and-set and not SELECT ... FOR UPDATE SKIP LOCKED: SQLite (the unit tests) cannot
// parse SKIP LOCKED, and one SQL path for both databases is what the tests can prove. It lists
// candidates, then claims each with an UPDATE guarded by the status it expects (pending, or
// checking with a stale claim) and RETURNING the row. Of two replicas going for one row, the second
// waits on the first's row lock and, under READ COMMITTED, re-checks the guard against the new row
// version: it no longer holds, so it gets no row back and moves to the next candidate. A check is
// therefore never claimed twice, and a claim that is still live is never taken.
//
// The price: a claim may return fewer than limit rows when it lost candidates to another replica.
// It returns none only when it found nothing claimable, so a drain loop that stops on an empty
// claim stops only when nothing is left for it. The replica tests (readiness_store_replicas_test.go)
// check these properties against Postgres with several replicas, each with its own connection pool.
func (s *ReadinessStore) ClaimReadinessChecks(ctx context.Context, limit int, now, staleBefore time.Time) ([]entity.ReadinessCheck, error) {
	var claimed []entity.ReadinessCheck
	claimedAt, stale := nullTime(now), nullTime(staleBefore)
	for len(claimed) < limit {
		if err := ctx.Err(); err != nil {
			return claimed, context.Cause(ctx)
		}
		candidates, err := s.q.ListReadinessCheckCandidates(ctx, sqlcgen.ListReadinessCheckCandidatesParams{
			StaleBefore: stale, MaxRows: int32(limit - len(claimed)),
		})
		if err != nil {
			return claimed, err
		}
		if len(candidates) == 0 {
			break
		}
		for _, id := range candidates {
			if err := ctx.Err(); err != nil {
				return claimed, context.Cause(ctx)
			}
			row, err := s.q.ClaimReadinessCheck(ctx, sqlcgen.ClaimReadinessCheckParams{
				ClaimedAt: claimedAt, RepositoryID: id, StaleBefore: stale,
			})
			if errors.Is(err, sql.ErrNoRows) {
				continue // another replica took it first
			}
			if err != nil {
				return claimed, err
			}
			claimed = append(claimed, toReadinessCheck(row))
		}
	}
	return claimed, nil
}

// FinishReadinessCheck ends a claim: done or failed records the outcome, pending hands the check
// back to the queue untouched. It applies only while the check is still checking with the claim at
// claimedAt, and reports whether it did. Any other status is an error.
func (s *ReadinessStore) FinishReadinessCheck(ctx context.Context, check entity.ReadinessCheck, claimedAt time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	var n int64
	var err error
	switch check.Status {
	case entity.ReadinessCheckDone, entity.ReadinessCheckFailed:
		n, err = s.q.FinishReadinessCheck(ctx, sqlcgen.FinishReadinessCheckParams{
			Status: string(check.Status), FinishedAt: nullTime(check.FinishedAt), CheckedSha: check.CheckedSHA,
			ProtectionCheckedAt: nullTime(check.ProtectionCheckedAt), ErrorCode: check.ErrorCode,
			RepositoryID: int64(check.RepositoryID), ClaimedAt: nullTime(claimedAt),
		})
	case entity.ReadinessCheckPending:
		n, err = s.q.HandBackReadinessCheck(ctx, sqlcgen.HandBackReadinessCheckParams{
			RepositoryID: int64(check.RepositoryID), ClaimedAt: nullTime(claimedAt),
		})
	default:
		return false, fmt.Errorf("finish readiness check: a claim ends as done, failed or pending, not %q", check.Status)
	}
	return n > 0, err
}

// ListReadinessChecks returns the queue rows of the given repositories, keyed by repository id.
func (s *ReadinessStore) ListReadinessChecks(ctx context.Context, repositoryIDs []uint64) (map[uint64]entity.ReadinessCheck, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	out := make(map[uint64]entity.ReadinessCheck, len(repositoryIDs))
	if len(repositoryIDs) == 0 {
		return out, nil
	}
	in, args := inList(repositoryIDs)
	rows, err := s.db.QueryContext(ctx, `SELECT repository_id, status, attempts, claimed_at, finished_at, checked_sha,
protection_checked_at, error_code, trigger_login
FROM repository_readiness_checks WHERE repository_id IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row sqlcgen.RepositoryReadinessCheck
		if err := rows.Scan(&row.RepositoryID, &row.Status, &row.Attempts, &row.ClaimedAt, &row.FinishedAt, &row.CheckedSha,
			&row.ProtectionCheckedAt, &row.ErrorCode, &row.TriggerLogin); err != nil {
			return nil, err
		}
		out[uint64(row.RepositoryID)] = toReadinessCheck(row)
	}
	return out, rows.Err()
}

// ReviewActivitySince summarises, per repository, the reviews submitted at or after since on its
// PRs. One grouped query counts them; "bot" mirrors entity.PullRequestReview.IsBot in SQL: the type
// Bot, or an unknown type (”) and a login ending in "[bot]". The suffix is tested with
// substr/length rather than LIKE so "_" and "%" in a login need no escaping, on either database.
// Every requested repository is in the result, zero when it had no review.
func (s *ReadinessStore) ReviewActivitySince(ctx context.Context, repositoryIDs []uint64, since time.Time) (map[uint64]entity.ReviewActivity, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	out := make(map[uint64]entity.ReviewActivity, len(repositoryIDs))
	for _, id := range repositoryIDs {
		out[id] = entity.ReviewActivity{}
	}
	if len(repositoryIDs) == 0 {
		return out, nil
	}
	in, args := inList(repositoryIDs)
	args = append(args, dbTime(since))
	rows, err := s.db.QueryContext(ctx, `SELECT p.repository_id, COUNT(*),
COUNT(CASE WHEN r.reviewer_type = 'Bot'
            OR (r.reviewer_type = '' AND length(r.reviewer_login) >= 5 AND substr(r.reviewer_login, length(r.reviewer_login) - 4) = '[bot]')
       THEN 1 END)
FROM pr_reviews r JOIN pull_requests p ON p.id = r.pull_request_id
WHERE p.repository_id IN (`+in+fmt.Sprintf(`) AND r.submitted_at >= $%d GROUP BY p.repository_id`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var repoID, total, bots int64
		if err := rows.Scan(&repoID, &total, &bots); err != nil {
			return nil, err
		}
		out[uint64(repoID)] = entity.ReviewActivity{AnyReview: total > 0, BotReview: bots > 0}
	}
	return out, rows.Err()
}
