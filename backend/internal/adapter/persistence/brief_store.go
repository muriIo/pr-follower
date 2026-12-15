package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence/sqlcgen"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
)

// BriefStore is the port.BriefStore and port.BriefStatusStore over pr_briefs, brief_usage,
// repository_brief_optouts and brief_provider_status. Claims are compare-and-set, with the same SQL
// on SQLite and Postgres (ADR-0012); writes converge and report whether they changed anything
// (ADR-0011).
type BriefStore struct {
	q *sqlcgen.Queries
}

var (
	_ port.BriefStore       = (*BriefStore)(nil)
	_ port.BriefStatusStore = (*BriefStore)(nil)
)

// NewBriefStore builds the store over db (Postgres, or SQLite in tests).
func NewBriefStore(db *sql.DB) *BriefStore {
	return &BriefStore{q: sqlcgen.New(db)}
}

func (s *BriefStore) GetBrief(ctx context.Context, key entity.BriefKey) (entity.Brief, error) {
	if err := ctx.Err(); err != nil {
		return entity.Brief{}, context.Cause(ctx)
	}
	row, err := s.q.GetBrief(ctx, sqlcgen.GetBriefParams{
		PullRequestID: int64(key.PullRequestID), HeadSha: key.HeadSHA, OwnedFilesHash: key.OwnedFilesHash, Locale: key.Locale,
	})
	return briefFromRow(row, err)
}

func (s *BriefStore) LatestBrief(ctx context.Context, prID uint64, ownedFilesHash, locale string) (entity.Brief, error) {
	if err := ctx.Err(); err != nil {
		return entity.Brief{}, context.Cause(ctx)
	}
	row, err := s.q.LatestBrief(ctx, sqlcgen.LatestBriefParams{PullRequestID: int64(prID), OwnedFilesHash: ownedFilesHash, Locale: locale})
	return briefFromRow(row, err)
}

func briefFromRow(row sqlcgen.PrBrief, err error) (entity.Brief, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return entity.Brief{}, entity.ErrNotFound
	}
	if err != nil {
		return entity.Brief{}, err
	}
	b := entity.Brief{
		BriefKey: entity.BriefKey{
			PullRequestID: uint64(row.PullRequestID), HeadSHA: row.HeadSha, OwnedFilesHash: row.OwnedFilesHash, Locale: row.Locale,
		},
		Status: entity.BriefStatus(row.Status), Provider: row.Provider, Model: row.Model, Host: row.ProviderHost, InputBytes: int(row.InputBytes),
		Trimmed: row.Trimmed, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt.UTC(), ErrorCode: row.ErrorCode,
		RunID: row.RunID, ClaimedAt: timeOrZero(row.ClaimedAt),
		Kept: row.Status == string(entity.BriefGenerating) && row.Body != "",
	}
	if row.Body != "" {
		_ = json.Unmarshal([]byte(row.Body), &b.Body) // a body this store wrote always parses
	}
	return b, nil
}

func (s *BriefStore) ClaimBrief(ctx context.Context, b entity.Brief, replace bool, staleBefore time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	at := dbTime(b.ClaimedAt)
	n, err := s.q.InsertBriefClaim(ctx, sqlcgen.InsertBriefClaimParams{
		PullRequestID: int64(b.PullRequestID), HeadSha: b.HeadSHA, OwnedFilesHash: b.OwnedFilesHash, Locale: b.Locale,
		CreatedBy: b.CreatedBy, CreatedAt: at, RunID: b.RunID,
	})
	if err != nil || n > 0 {
		return n > 0, err
	}
	also := string(entity.BriefFailed)
	if replace {
		also = string(entity.BriefReady)
	}
	n, err = s.q.TakeBriefClaim(ctx, sqlcgen.TakeBriefClaimParams{
		CreatedBy: b.CreatedBy, ClaimedAt: nullTime(b.ClaimedAt), RunID: b.RunID,
		PullRequestID: int64(b.PullRequestID), HeadSha: b.HeadSHA, OwnedFilesHash: b.OwnedFilesHash, Locale: b.Locale,
		StaleBefore: nullTime(staleBefore), AlsoStatus: also,
	})
	return n > 0, err
}

func (s *BriefStore) FinishBrief(ctx context.Context, b entity.Brief) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	body, err := json.Marshal(b.Body)
	if err != nil {
		return false, err
	}
	createdAt := b.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	n, err := s.q.FinishBrief(ctx, sqlcgen.FinishBriefParams{
		Status: string(b.Status), Body: string(body), Provider: b.Provider, Model: b.Model, ProviderHost: b.Host, InputBytes: int64(b.InputBytes),
		Trimmed: b.Trimmed, ErrorCode: b.ErrorCode, CreatedBy: b.CreatedBy, CreatedAt: dbTime(createdAt),
		PullRequestID: int64(b.PullRequestID), HeadSha: b.HeadSHA, OwnedFilesHash: b.OwnedFilesHash, Locale: b.Locale, RunID: b.RunID,
	})
	return n > 0, err
}

func (s *BriefStore) RestoreBrief(ctx context.Context, key entity.BriefKey, runID string) (bool, error) {
	// A run that was cancelled must still give its brief back (ADR-0007).
	ctx = context.WithoutCancel(ctx)
	n, err := s.q.RestoreBrief(ctx, sqlcgen.RestoreBriefParams{
		PullRequestID: int64(key.PullRequestID), HeadSha: key.HeadSHA, OwnedFilesHash: key.OwnedFilesHash, Locale: key.Locale, RunID: runID,
	})
	return n > 0, err
}

func (s *BriefStore) ReleaseBrief(ctx context.Context, key entity.BriefKey, runID string) (bool, error) {
	if restored, err := s.RestoreBrief(ctx, key, runID); err != nil || restored {
		return restored, err
	}
	// A cancel must still release its claim: ignore the request's cancellation (ADR-0007).
	ctx = context.WithoutCancel(ctx)
	n, err := s.q.ReleaseBrief(ctx, sqlcgen.ReleaseBriefParams{
		PullRequestID: int64(key.PullRequestID), HeadSha: key.HeadSHA, OwnedFilesHash: key.OwnedFilesHash, Locale: key.Locale, RunID: runID,
	})
	return n > 0, err
}

func (s *BriefStore) RecordBriefUsage(ctx context.Context, userID uint64, runID string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	return s.q.InsertBriefUsage(ctx, sqlcgen.InsertBriefUsageParams{RunID: runID, UserID: int64(userID), UsedAt: dbTime(at)})
}

func (s *BriefStore) CountBriefUsage(ctx context.Context, userID uint64, since time.Time) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, context.Cause(ctx)
	}
	n, err := s.q.CountBriefUsage(ctx, sqlcgen.CountBriefUsageParams{UserID: int64(userID), UsedAt: dbTime(since)})
	return int(n), err
}

func (s *BriefStore) GetBriefOptout(ctx context.Context, repositoryID uint64) (entity.BriefOptout, error) {
	if err := ctx.Err(); err != nil {
		return entity.BriefOptout{}, context.Cause(ctx)
	}
	row, err := s.q.GetBriefOptout(ctx, int64(repositoryID))
	if errors.Is(err, sql.ErrNoRows) {
		return entity.BriefOptout{}, entity.ErrNotFound
	}
	if err != nil {
		return entity.BriefOptout{}, err
	}
	return entity.BriefOptout{RepositoryID: uint64(row.RepositoryID), DisabledBy: row.DisabledBy, DisabledAt: row.DisabledAt.UTC()}, nil
}

func (s *BriefStore) DisableBriefs(ctx context.Context, optout entity.BriefOptout, userID uint64) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	n, err := s.q.InsertBriefOptout(ctx, sqlcgen.InsertBriefOptoutParams{
		RepositoryID: int64(optout.RepositoryID), DisabledByUserID: sql.NullInt64{Int64: int64(userID), Valid: userID != 0},
		DisabledBy: optout.DisabledBy, DisabledAt: dbTime(optout.DisabledAt),
	})
	return n > 0, err
}

func (s *BriefStore) EnableBriefs(ctx context.Context, repositoryID uint64) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	n, err := s.q.DeleteBriefOptout(ctx, int64(repositoryID))
	return n > 0, err
}

func (s *BriefStore) GetBriefStatus(ctx context.Context, fingerprint string) (entity.BriefProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return entity.BriefProviderStatus{}, context.Cause(ctx)
	}
	row, err := s.q.GetBriefStatus(ctx, fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return entity.BriefProviderStatus{}, entity.ErrNotFound
	}
	if err != nil {
		return entity.BriefProviderStatus{}, err
	}
	return entity.BriefProviderStatus{
		Fingerprint: row.ConfigFingerprint, Provider: row.Provider, Model: row.Model, Host: row.Host, KeyHint: row.KeyHint,
		State: entity.BriefState(row.State), Problems: splitProblems(row.Problems),
		CheckedAt: timeOrZero(row.CheckedAt), NextCheckAt: row.NextCheckAt.UTC(),
	}, nil
}

func (s *BriefStore) ClaimBriefProbe(ctx context.Context, st entity.BriefProviderStatus, replica string, now, staleBefore time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	if err := s.q.InsertBriefStatus(ctx, sqlcgen.InsertBriefStatusParams{
		ConfigFingerprint: st.Fingerprint, Provider: st.Provider, Model: st.Model, Host: st.Host, KeyHint: st.KeyHint,
		State: string(st.State), Problems: strings.Join(st.Problems, ","), NextCheckAt: dbTime(now),
	}); err != nil {
		return false, err
	}
	n, err := s.q.ClaimBriefProbe(ctx, sqlcgen.ClaimBriefProbeParams{
		ClaimedBy: replica, Now: nullTime(now), ConfigFingerprint: st.Fingerprint, StaleBefore: nullTime(staleBefore),
	})
	return n > 0, err
}

// SaveBriefStatus moves the row by compare-and-set on what it read, so of several replicas saving
// the same move exactly one reports it; a save that moves nothing only records the check.
func (s *BriefStore) SaveBriefStatus(ctx context.Context, st entity.BriefProviderStatus) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	problems := strings.Join(st.Problems, ",")
	for range 3 {
		prev, err := s.GetBriefStatus(ctx, st.Fingerprint)
		if errors.Is(err, entity.ErrNotFound) {
			if _, err := s.ClaimBriefProbe(ctx, st, "", st.CheckedAt, st.CheckedAt); err != nil { // creates the row
				return false, err
			}
			continue
		}
		if err != nil {
			return false, err
		}
		if prev.State == st.State && slices.Equal(prev.Problems, st.Problems) {
			return false, s.q.TouchBriefStatus(ctx, sqlcgen.TouchBriefStatusParams{
				CheckedAt: nullTime(st.CheckedAt), NextCheckAt: dbTime(st.NextCheckAt), ConfigFingerprint: st.Fingerprint,
			})
		}
		n, err := s.q.ChangeBriefState(ctx, sqlcgen.ChangeBriefStateParams{
			State: string(st.State), Problems: problems, Provider: st.Provider, Model: st.Model, Host: st.Host, KeyHint: st.KeyHint,
			CheckedAt: nullTime(st.CheckedAt), NextCheckAt: dbTime(st.NextCheckAt), ConfigFingerprint: st.Fingerprint,
			PreviousState: string(prev.State), PreviousProblems: strings.Join(prev.Problems, ","),
		})
		if err != nil || n > 0 {
			return n > 0, err
		}
		// Another writer moved it meanwhile: read again.
	}
	return false, nil
}

func splitProblems(raw string) []string {
	if raw == "" {
		return []string{}
	}
	return strings.Split(raw, ",")
}
