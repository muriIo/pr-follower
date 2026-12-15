package persistence_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/database"
)

// briefReplicas gives n replicas their own *sql.DB and BriefStore against one Postgres, as separate
// API processes would have. Skipped without TEST_DATABASE_URL.
func briefReplicas(t *testing.T, n int) []*persistence.BriefStore {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	stores := make([]*persistence.BriefStore, n)
	for i := range stores {
		db, err := database.Connect(context.Background(), database.Options{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2})
		if err != nil {
			t.Fatalf("replica %d: connect: %v", i, err)
		}
		t.Cleanup(func() { _ = db.Close() })
		stores[i] = persistence.NewBriefStore(db)
	}
	return stores
}

// Readers on every replica click "Gerar resumo" for the same key at once: one generation runs.
// Then a stale claim is raced for: again one replica takes it.
func TestBriefStore_ReplicasRaceForOneClaim(t *testing.T) {
	stores := briefReplicas(t, 6)
	dsn := os.Getenv("TEST_DATABASE_URL")
	db, err := database.Connect(context.Background(), database.Options{DSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, prID := briefPR(t, db)
	key := entity.BriefKey{PullRequestID: prID, HeadSHA: "sha1", OwnedFilesHash: "h", Locale: "pt-BR"}
	ctx := context.Background()

	race := func(at time.Time, replace bool) []string {
		var mu sync.Mutex
		var wg sync.WaitGroup
		var winners []string
		for i, store := range stores {
			for j := range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					run := fmt.Sprintf("r-%d-%d-%d", at.Unix(), i, j)
					ok, err := store.ClaimBrief(ctx, entity.Brief{BriefKey: key, RunID: run, CreatedBy: "ana", ClaimedAt: at}, replace, at.Add(-2*time.Minute))
					if err != nil {
						t.Error(err)
						return
					}
					if ok {
						mu.Lock()
						winners = append(winners, run)
						mu.Unlock()
					}
				}()
			}
		}
		wg.Wait()
		return winners
	}

	t0 := time.Now().UTC().Truncate(time.Microsecond)
	first := race(t0, false)
	if len(first) != 1 {
		t.Fatalf("one claim among 24 clicks on 6 replicas, got %v", first)
	}
	if again := race(t0.Add(time.Minute), false); len(again) != 0 {
		t.Fatalf("a live claim holds, got %v", again)
	}
	stale := race(t0.Add(3*time.Minute), false)
	if len(stale) != 1 {
		t.Fatalf("one replica takes the stale claim, got %v", stale)
	}
	got, err := stores[0].GetBrief(ctx, key)
	if err != nil || got.RunID != stale[0] || got.Status != entity.BriefGenerating {
		t.Fatalf("the row is the stale race's winner, got %+v %v", got, err)
	}
	// Only the run holding the claim may finish it.
	if ok, err := stores[1].FinishBrief(ctx, entity.Brief{BriefKey: key, RunID: first[0], Status: entity.BriefReady}); err != nil || ok {
		t.Fatalf("a run that lost its claim cannot finish: %v %v", ok, err)
	}
}

// Every replica probes and saves the same new state at once: the move is announced once.
func TestBriefStatusStore_ReplicasAnnounceAMoveOnce(t *testing.T) {
	stores := briefReplicas(t, 6)
	ctx := context.Background()
	fp := fmt.Sprintf("fp-replicas-%d", time.Now().UnixNano())
	t0 := time.Now().UTC()
	st := briefStatus(fp)
	st.NextCheckAt = t0
	claimed := 0
	for i, store := range stores {
		ok, err := store.ClaimBriefProbe(ctx, st, fmt.Sprintf("replica-%d", i), t0, t0.Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			claimed++
		}
	}
	if claimed != 1 {
		t.Fatalf("one replica probes, got %d", claimed)
	}
	refused := st
	refused.State, refused.Problems, refused.NextCheckAt = entity.BriefStateKeyRefused, []string{"key_refused"}, t0.Add(30*time.Minute)
	var mu sync.Mutex
	var wg sync.WaitGroup
	changes := 0
	for _, store := range stores {
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				changed, err := store.SaveBriefStatus(ctx, refused)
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
	}
	wg.Wait()
	if changes != 1 {
		t.Fatalf("a revoked key is announced once across replicas, got %d", changes)
	}
}
