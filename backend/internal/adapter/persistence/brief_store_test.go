package persistence_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// briefPR stores a repository with one PR and returns both ids.
func briefPR(t *testing.T, db *sql.DB) (repoID, prID uint64) {
	t.Helper()
	repo := readinessRepos(t, db, 1)[0]
	pr := &entity.PullRequest{RepositoryID: repo, RepositoryName: "acme/x", GitHubPRID: int64(repo)*10 + 7, Number: 1, Title: "t",
		State: entity.PRStateOpen, HeadSHA: "sha1"}
	if err := persistence.NewPullRequestRepository(db).Upsert(context.Background(), pr); err != nil {
		t.Fatal(err)
	}
	return repo, pr.ID
}

func TestBriefStore_OneClaimPerKeyUntilItGoesStaleOrIsReplaced(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			_, prID := briefPR(t, db)
			key := entity.BriefKey{PullRequestID: prID, HeadSHA: "sha1", OwnedFilesHash: "h", Locale: "pt-BR"}
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			claim := func(run string, at time.Time, replace bool) bool {
				ok, err := store.ClaimBrief(ctx, entity.Brief{BriefKey: key, RunID: run, CreatedBy: "ana", ClaimedAt: at}, replace, at.Add(-2*time.Minute))
				if err != nil {
					t.Fatal(err)
				}
				return ok
			}

			if _, err := store.GetBrief(ctx, key); !errors.Is(err, entity.ErrNotFound) {
				t.Fatalf("no brief yet: %v", err)
			}
			if !claim("r1", t0, false) {
				t.Fatal("the first claim is made")
			}
			if claim("r2", t0.Add(time.Minute), false) {
				t.Fatal("a live claim wins")
			}
			got, _ := store.GetBrief(ctx, key)
			if got.Status != entity.BriefGenerating || got.RunID != "r1" {
				t.Fatalf("generating by r1, got %+v", got)
			}
			if !claim("r3", t0.Add(3*time.Minute), false) {
				t.Fatal("a claim older than two minutes may be taken")
			}
			body := entity.BriefBody{Summary: []string{"ok"}}
			if done, err := store.FinishBrief(ctx, entity.Brief{BriefKey: key, RunID: "r1", Status: entity.BriefReady, Body: body}); err != nil || done {
				t.Fatalf("a run that lost its claim cannot finish it: %v %v", done, err)
			}
			done, err := store.FinishBrief(ctx, entity.Brief{BriefKey: key, RunID: "r3", Status: entity.BriefReady, Body: body,
				Provider: "anthropic", Model: "m", Host: "gw.acme.internal", InputBytes: 42, Trimmed: true, CreatedBy: "ana", CreatedAt: t0.Add(4 * time.Minute)})
			if err != nil || !done {
				t.Fatalf("the holder finishes: %v %v", done, err)
			}
			got, _ = store.GetBrief(ctx, key)
			if got.Status != entity.BriefReady || got.Body.Summary[0] != "ok" || got.Provider != "anthropic" || got.Host != "gw.acme.internal" || got.InputBytes != 42 || !got.Trimmed || got.CreatedBy != "ana" {
				t.Fatalf("stored brief: %+v", got)
			}
			if claim("r4", t0.Add(10*time.Minute), false) {
				t.Fatal("a ready brief is served, not claimed again")
			}
			if !claim("r5", t0.Add(10*time.Minute), true) {
				t.Fatal("\"Gerar de novo\" replaces a ready brief")
			}
			if held, err := store.ReleaseBrief(ctx, key, "other"); err != nil || held {
				t.Fatalf("another run held nothing: %v %v", held, err)
			}
			if _, err := store.GetBrief(ctx, key); err != nil {
				t.Fatal("another run's release leaves the claim alone")
			}
			if held, err := store.ReleaseBrief(ctx, key, "r5"); err != nil || !held {
				t.Fatalf("the holder releases: %v %v", held, err)
			}
			if back, err := store.GetBrief(ctx, key); err != nil || back.Status != entity.BriefReady || !back.CreatedAt.Equal(t0.Add(4*time.Minute)) {
				t.Fatalf("a cancelled \"Gerar de novo\" leaves the brief there was: %+v %v", back, err)
			}
		})
	}
}

func TestBriefStore_FailedBriefIsClaimedAgainAndLatestFindsAnyHead(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			_, prID := briefPR(t, db)
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			old := entity.BriefKey{PullRequestID: prID, HeadSHA: "old", OwnedFilesHash: "h", Locale: "en-US"}
			if ok, _ := store.ClaimBrief(ctx, entity.Brief{BriefKey: old, RunID: "a", ClaimedAt: t0}, false, t0); !ok {
				t.Fatal("claim")
			}
			if _, err := store.FinishBrief(ctx, entity.Brief{BriefKey: old, RunID: "a", Status: entity.BriefFailed, ErrorCode: "brief_key_refused", CreatedAt: t0}); err != nil {
				t.Fatal(err)
			}
			if ok, _ := store.ClaimBrief(ctx, entity.Brief{BriefKey: old, RunID: "b", ClaimedAt: t0.Add(time.Second)}, false, t0); !ok {
				t.Fatal("a failed brief may be tried again at once")
			}
			if _, err := store.FinishBrief(ctx, entity.Brief{BriefKey: old, RunID: "b", Status: entity.BriefReady, CreatedAt: t0.Add(time.Second)}); err != nil {
				t.Fatal(err)
			}
			latest, err := store.LatestBrief(ctx, prID, "h", "en-US")
			if err != nil || latest.HeadSHA != "old" {
				t.Fatalf("latest: %+v %v", latest, err)
			}
			if _, err := store.LatestBrief(ctx, prID, "h", "pt-BR"); !errors.Is(err, entity.ErrNotFound) {
				t.Fatalf("another locale has none: %v", err)
			}
		})
	}
}

// "Gerar de novo" must not cost the reader the brief there is: it stays on the row until the new
// one is stored, whoever takes the claim over and however the run ends.
func TestBriefStore_ABriefBeingReplacedIsKeptUntilTheNewOneIsStored(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			_, prID := briefPR(t, db)
			key := entity.BriefKey{PullRequestID: prID, HeadSHA: "sha1", OwnedFilesHash: "h", Locale: "pt-BR"}
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			claim := func(run, by string, at time.Time, replace bool) {
				t.Helper()
				if ok, err := store.ClaimBrief(ctx, entity.Brief{BriefKey: key, RunID: run, CreatedBy: by, ClaimedAt: at}, replace, at.Add(-time.Minute)); err != nil || !ok {
					t.Fatalf("claim %s: %v %v", run, ok, err)
				}
			}
			finish := func(run, by, text string, status entity.BriefStatus, at time.Time) {
				t.Helper()
				if ok, err := store.FinishBrief(ctx, entity.Brief{BriefKey: key, RunID: run, CreatedBy: by, Status: status, Body: entity.BriefBody{Summary: []string{text}},
					Provider: "openai", Model: "m", Host: "ollama", InputBytes: 42, Trimmed: true, CreatedAt: at}); err != nil || !ok {
					t.Fatalf("finish %s: %v %v", run, ok, err)
				}
			}
			restore := func(run string) bool {
				t.Helper()
				ok, err := store.RestoreBrief(ctx, key, run)
				if err != nil {
					t.Fatal(err)
				}
				return ok
			}

			claim("r1", "ana", t0, false)
			if got, _ := store.GetBrief(ctx, key); got.Kept {
				t.Fatal("a first generation replaces nothing")
			}
			if restore("r1") {
				t.Fatal("a first generation has nothing to restore")
			}
			finish("r1", "ana", "first", entity.BriefReady, t0)

			claim("r2", "bruno", t0.Add(time.Hour), true)
			claim("r3", "carla", t0.Add(2*time.Hour), true) // r2's replica went away
			if got, _ := store.GetBrief(ctx, key); got.Status != entity.BriefGenerating || !got.Kept || got.Body.Summary[0] != "first" {
				t.Fatalf("while replacing: %+v", got)
			}
			if restore("r2") {
				t.Fatal("a run that lost its claim restores nothing")
			}
			if !restore("r3") {
				t.Fatal("the holder puts the brief back")
			}
			got, err := store.GetBrief(ctx, key)
			if err != nil || got.Status != entity.BriefReady || got.Kept || got.Body.Summary[0] != "first" || got.CreatedBy != "ana" || !got.CreatedAt.Equal(t0) ||
				got.Provider != "openai" || got.Model != "m" || got.Host != "ollama" || got.InputBytes != 42 || !got.Trimmed || got.ErrorCode != "" {
				t.Fatalf("restored: %+v %v", got, err)
			}

			claim("r4", "bruno", t0.Add(3*time.Hour), true)
			finish("r4", "bruno", "second", entity.BriefReady, t0.Add(3*time.Hour))
			if got, _ := store.GetBrief(ctx, key); got.Body.Summary[0] != "second" || got.CreatedBy != "bruno" {
				t.Fatalf("replaced: %+v", got)
			}
		})
	}
}

// Only a ready brief is worth keeping: a failed one, or nothing, leaves no row behind.
func TestBriefStore_ReleasingAFirstOrFailedGenerationLeavesNothing(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			_, prID := briefPR(t, db)
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			for _, failedBefore := range []bool{false, true} {
				key := entity.BriefKey{PullRequestID: prID, HeadSHA: fmt.Sprint(failedBefore), OwnedFilesHash: "h", Locale: "pt-BR"}
				run := func(id string) {
					if ok, err := store.ClaimBrief(ctx, entity.Brief{BriefKey: key, RunID: id, ClaimedAt: t0}, false, t0); err != nil || !ok {
						t.Fatalf("claim: %v %v", ok, err)
					}
				}
				if failedBefore {
					run("a")
					if _, err := store.FinishBrief(ctx, entity.Brief{BriefKey: key, RunID: "a", Status: entity.BriefFailed, ErrorCode: "brief_key_refused", CreatedAt: t0}); err != nil {
						t.Fatal(err)
					}
				}
				run("b")
				if held, err := store.ReleaseBrief(ctx, key, "b"); err != nil || !held {
					t.Fatalf("the holder releases: %v %v", held, err)
				}
				if got, err := store.GetBrief(ctx, key); !errors.Is(err, entity.ErrNotFound) {
					t.Fatalf("failed before %v: %+v %v", failedBefore, got, err)
				}
			}
		})
	}
}

func TestBriefStore_UsageCountsEachRunOnce(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			user := testUserID(t, 7)
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			run := fmt.Sprintf("run-%d", user)
			for range 2 {
				if err := store.RecordBriefUsage(ctx, user, run, t0); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.RecordBriefUsage(ctx, user, run+"-old", t0.Add(-25*time.Hour)); err != nil {
				t.Fatal(err)
			}
			n, err := store.CountBriefUsage(ctx, user, t0.Add(-24*time.Hour))
			if err != nil || n != 1 {
				t.Fatalf("a retried request counts once and old ones are outside the window: %d %v", n, err)
			}
		})
	}
}

func TestBriefStore_OptoutIsIdempotent(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			at := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
			if _, err := store.GetBriefOptout(ctx, repo); !errors.Is(err, entity.ErrNotFound) {
				t.Fatalf("on by default: %v", err)
			}
			if changed, err := store.DisableBriefs(ctx, entity.BriefOptout{RepositoryID: repo, DisabledBy: "ana", DisabledAt: at}, 0); err != nil || !changed {
				t.Fatalf("first: %v %v", changed, err)
			}
			if changed, _ := store.DisableBriefs(ctx, entity.BriefOptout{RepositoryID: repo, DisabledBy: "bruno", DisabledAt: at.Add(time.Hour)}, 0); changed {
				t.Fatal("a second opt-out changes nothing")
			}
			got, err := store.GetBriefOptout(ctx, repo)
			if err != nil || got.DisabledBy != "ana" || !got.DisabledAt.Equal(at) {
				t.Fatalf("the first one is kept: %+v %v", got, err)
			}
			if changed, _ := store.EnableBriefs(ctx, repo); !changed {
				t.Fatal("turning on removes it")
			}
			if changed, _ := store.EnableBriefs(ctx, repo); changed {
				t.Fatal("turning on twice changes nothing")
			}
		})
	}
}

func briefStatus(fp string) entity.BriefProviderStatus {
	return entity.BriefProviderStatus{Fingerprint: fp, Provider: "anthropic", Model: "m", Host: "api.anthropic.com", KeyHint: "…abcd", State: entity.BriefStateUnchecked}
}

func TestBriefStatusStore_OneReplicaProbesAndChangesAreReportedOnce(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			fp := fmt.Sprintf("fp-%d", testUserID(t, 3))
			t0 := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)

			if _, err := store.GetBriefStatus(ctx, fp); !errors.Is(err, entity.ErrNotFound) {
				t.Fatalf("unknown configuration: %v", err)
			}
			st := briefStatus(fp)
			st.NextCheckAt = t0
			if ok, err := store.ClaimBriefProbe(ctx, st, "replica-a", t0, t0.Add(-time.Minute)); err != nil || !ok {
				t.Fatalf("the first replica claims the probe: %v %v", ok, err)
			}
			if ok, _ := store.ClaimBriefProbe(ctx, st, "replica-b", t0, t0.Add(-time.Minute)); ok {
				t.Fatal("a live claim keeps others out")
			}
			ready := st
			ready.State, ready.CheckedAt, ready.NextCheckAt = entity.BriefStateReady, t0, t0.Add(30*time.Minute)
			if changed, err := store.SaveBriefStatus(ctx, ready); err != nil || !changed {
				t.Fatalf("unchecked -> ready is a change: %v %v", changed, err)
			}
			if changed, _ := store.SaveBriefStatus(ctx, ready); changed {
				t.Fatal("the same state again is no change")
			}
			if ok, _ := store.ClaimBriefProbe(ctx, st, "replica-b", t0.Add(time.Minute), t0); ok {
				t.Fatal("no probe before next_check_at")
			}
			if ok, _ := store.ClaimBriefProbe(ctx, st, "replica-b", t0.Add(31*time.Minute), t0.Add(30*time.Minute)); !ok {
				t.Fatal("a due probe is claimed")
			}
			refused := ready
			refused.State, refused.Problems = entity.BriefStateKeyRefused, []string{"key_refused"}
			if changed, _ := store.SaveBriefStatus(ctx, refused); !changed {
				t.Fatal("ready -> key_refused is a change")
			}
			got, err := store.GetBriefStatus(ctx, fp)
			if err != nil || got.State != entity.BriefStateKeyRefused || len(got.Problems) != 1 || got.KeyHint != "…abcd" || !got.CheckedAt.Equal(t0) {
				t.Fatalf("stored: %+v %v", got, err)
			}
		})
	}
}

func TestBriefStatusStore_ConcurrentSavesAnnounceAMoveOnce(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewBriefStore(db)
			ctx := context.Background()
			fp := fmt.Sprintf("fp-%d", testUserID(t, 4))
			t0 := time.Now().UTC()
			st := briefStatus(fp)
			st.NextCheckAt = t0
			if _, err := store.ClaimBriefProbe(ctx, st, "a", t0, t0); err != nil {
				t.Fatal(err)
			}
			ready := st
			ready.State, ready.NextCheckAt = entity.BriefStateReady, t0.Add(time.Hour)
			var wg sync.WaitGroup
			var mu sync.Mutex
			changes := 0
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					changed, err := store.SaveBriefStatus(ctx, ready)
					if err != nil {
						t.Error(err)
					}
					if changed {
						mu.Lock()
						changes++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			if changes != 1 {
				t.Fatalf("one move is announced once, got %d", changes)
			}
		})
	}
}
