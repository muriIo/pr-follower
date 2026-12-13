package persistence_test

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

var readinessSeq atomic.Int64

// readinessRepos stores n repositories (one shared Postgres database means unique GitHub ids) and
// returns their ids.
func readinessRepos(t *testing.T, db *sql.DB, n int) []uint64 {
	t.Helper()
	repos := persistence.NewRepositoryRepository(db)
	base := time.Now().UnixNano()%1_000_000_000*1000 + readinessSeq.Add(100)
	ids := make([]uint64, 0, n)
	for i := 0; i < n; i++ {
		repo := &entity.Repository{GitHubRepoID: base + int64(i), Owner: "acme", Name: fmt.Sprintf("r%d", base+int64(i)), FullName: fmt.Sprintf("acme/r%d", base+int64(i)), DefaultBranch: "main"}
		if err := repos.Upsert(context.Background(), repo); err != nil {
			t.Fatalf("store repository: %v", err)
		}
		ids = append(ids, repo.ID)
	}
	return ids
}

// emptyReadinessQueue clears the queue of the (shared) Postgres test database: a claim takes any
// pending row, so a test counting claims must start from none. Nothing else in the package uses
// the table, and these tests do not run in parallel.
func emptyReadinessQueue(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`DELETE FROM repository_readiness_checks`); err != nil {
		t.Fatalf("empty the readiness queue: %v", err)
	}
}

func TestReadinessStore_SaveReturnsOnlyRealChanges(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]

			items := []entity.ReadinessItem{
				{Key: entity.ReadinessPRTemplate, State: entity.ReadinessMissing},
				{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: ".github/CODEOWNERS"},
			}
			changes, err := store.SaveReadinessItems(ctx, repo, items)
			if err != nil {
				t.Fatal(err)
			}
			want := []entity.ReadinessChange{
				{Key: entity.ReadinessCodeowners, From: "", To: entity.ReadinessDone, EvidencePath: ".github/CODEOWNERS"},
				{Key: entity.ReadinessPRTemplate, From: "", To: entity.ReadinessMissing},
			}
			if fmt.Sprint(changes) != fmt.Sprint(want) {
				t.Fatalf("first save = %+v, want %+v (ordered by key)", changes, want)
			}

			if changes, err := store.SaveReadinessItems(ctx, repo, items); err != nil || len(changes) != 0 {
				t.Fatalf("redelivery = %+v, %v; want nothing", changes, err)
			}

			// Evidence moves, state does not: stored, not announced.
			moved := []entity.ReadinessItem{{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: "CODEOWNERS"}}
			if changes, err := store.SaveReadinessItems(ctx, repo, moved); err != nil || len(changes) != 0 {
				t.Fatalf("evidence-only = %+v, %v; want no change", changes, err)
			}
			got, err := store.ListReadinessItems(ctx, []uint64{repo, 999999999})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || len(got[repo]) != 2 {
				t.Fatalf("ListReadinessItems = %+v", got)
			}
			for _, it := range got[repo] {
				if it.Key == entity.ReadinessCodeowners && it.EvidencePath != "CODEOWNERS" {
					t.Fatalf("evidence not stored: %+v", it)
				}
			}

			flipped := []entity.ReadinessItem{{Key: entity.ReadinessCodeowners, State: entity.ReadinessMissing}}
			changes, err = store.SaveReadinessItems(ctx, repo, flipped)
			if err != nil || len(changes) != 1 || changes[0].From != entity.ReadinessDone || changes[0].To != entity.ReadinessMissing {
				t.Fatalf("done -> missing = %+v, %v", changes, err)
			}
			if changes[0].EvidencePath != "" {
				t.Fatalf("a missing item has no evidence: %+v", changes[0])
			}

			if empty, err := store.ListReadinessItems(ctx, nil); err != nil || len(empty) != 0 {
				t.Fatalf("no ids: %+v, %v", empty, err)
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := store.SaveReadinessItems(canceled, repo, items); err == nil {
				t.Fatal("expected cancellation error")
			}
		})
	}
}

func TestReadinessStore_DismissalsKeepTheFirstAndRestoreReportsExistence(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

			first := entity.ReadinessDismissal{RepositoryID: repo, ItemKey: entity.ReadinessLinterConfig, DismissedByLogin: "ana", DismissedAt: at}
			if isNew, err := store.DismissReadinessItem(ctx, first); err != nil || !isNew {
				t.Fatalf("first dismissal = %v, %v", isNew, err)
			}
			second := first
			second.DismissedByLogin, second.DismissedAt = "bob", at.Add(time.Hour)
			if isNew, err := store.DismissReadinessItem(ctx, second); err != nil || isNew {
				t.Fatalf("second dismissal = %v, %v; want not new", isNew, err)
			}
			got, err := store.ListReadinessDismissals(ctx, []uint64{repo})
			if err != nil || len(got[repo]) != 1 {
				t.Fatalf("ListReadinessDismissals = %+v, %v", got, err)
			}
			if d := got[repo][0]; d.DismissedByLogin != "ana" || !d.DismissedAt.Equal(at) || d.DismissedByUserID != 0 || d.ItemKey != entity.ReadinessLinterConfig {
				t.Fatalf("the first dismissal must be kept: %+v", d)
			}

			if existed, err := store.RestoreReadinessItem(ctx, repo, entity.ReadinessLinterConfig); err != nil || !existed {
				t.Fatalf("restore = %v, %v", existed, err)
			}
			if existed, err := store.RestoreReadinessItem(ctx, repo, entity.ReadinessLinterConfig); err != nil || existed {
				t.Fatalf("second restore = %v, %v; want none to restore", existed, err)
			}
			if got, _ := store.ListReadinessDismissals(ctx, []uint64{repo}); len(got) != 0 {
				t.Fatalf("restored dismissal still listed: %+v", got)
			}
		})
	}
}

func TestReadinessStore_DismissalKeepsTheUserWhoMadeIt(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			users := persistence.NewUserRepository(db, testCipher(t))
			user := &entity.User{GitHubID: time.Now().UnixNano() % 1_000_000_000, Login: "ana", Teams: []string{}}
			if err := users.Upsert(ctx, user); err != nil {
				t.Fatal(err)
			}
			d := entity.ReadinessDismissal{RepositoryID: repo, ItemKey: entity.ReadinessPRTemplate, DismissedByUserID: user.ID, DismissedByLogin: "ana", DismissedAt: time.Now().UTC()}
			if _, err := store.DismissReadinessItem(ctx, d); err != nil {
				t.Fatal(err)
			}
			got, err := store.ListReadinessDismissals(ctx, []uint64{repo})
			if err != nil || got[repo][0].DismissedByUserID != user.ID {
				t.Fatalf("dismissed-by user = %+v, %v; want %d", got, err, user.ID)
			}
		})
	}
}

func TestReadinessStore_EnqueueFollowsTheQueueRules(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			emptyReadinessQueue(t, db)
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
			stale := t0.Add(-5 * time.Minute)

			status := func() entity.ReadinessCheck {
				t.Helper()
				m, err := store.ListReadinessChecks(ctx, []uint64{repo, 999999999})
				if err != nil {
					t.Fatal(err)
				}
				return m[repo]
			}
			if m, err := store.ListReadinessChecks(ctx, []uint64{repo}); err != nil || len(m) != 0 {
				t.Fatalf("never queued: %+v, %v", m, err)
			}

			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "ana", stale); err != nil || !changed {
				t.Fatalf("first enqueue = %v, %v", changed, err)
			}
			if c := status(); c.Status != entity.ReadinessCheckPending || c.TriggerLogin != "ana" || !c.ClaimedAt.IsZero() || !c.FinishedAt.IsZero() || !c.ProtectionCheckedAt.IsZero() {
				t.Fatalf("queued row = %+v", c)
			}
			// Already pending: unchanged, but a non-empty trigger replaces the old one.
			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "bob", stale); err != nil || changed {
				t.Fatalf("enqueue over pending = %v, %v; want no status change", changed, err)
			}
			if c := status(); c.TriggerLogin != "bob" {
				t.Fatalf("trigger = %q, want bob", c.TriggerLogin)
			}
			if _, err := store.EnqueueReadinessCheck(ctx, repo, "", stale); err != nil {
				t.Fatal(err)
			}
			if c := status(); c.TriggerLogin != "bob" {
				t.Fatalf("an empty trigger must not erase bob: %q", c.TriggerLogin)
			}

			claimed, err := store.ClaimReadinessChecks(ctx, 10, t0, stale)
			if err != nil || len(claimed) != 1 {
				t.Fatalf("claim = %+v, %v", claimed, err)
			}
			// Being run with a fresh claim: left alone.
			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "cy", stale); err != nil || changed {
				t.Fatalf("enqueue over a live claim = %v, %v", changed, err)
			}
			if c := status(); c.Status != entity.ReadinessCheckChecking || c.TriggerLogin != "bob" {
				t.Fatalf("a live claim must be left alone: %+v", c)
			}
			// The claim went stale: re-queued.
			later := t0.Add(10 * time.Minute)
			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "cy", later.Add(-5*time.Minute)); err != nil || !changed {
				t.Fatalf("enqueue over a stale claim = %v, %v", changed, err)
			}
			if c := status(); c.Status != entity.ReadinessCheckPending || c.TriggerLogin != "cy" {
				t.Fatalf("stale claim re-queued = %+v", c)
			}

			// A finished check is re-queued by anyone, and "" means nobody in particular.
			claimed, _ = store.ClaimReadinessChecks(ctx, 10, later, later.Add(-5*time.Minute))
			done := claimed[0]
			done.Status, done.FinishedAt = entity.ReadinessCheckDone, later.Add(time.Second)
			if ok, err := store.FinishReadinessCheck(ctx, done, claimed[0].ClaimedAt); err != nil || !ok {
				t.Fatalf("finish = %v, %v", ok, err)
			}
			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "", later); err != nil || !changed {
				t.Fatalf("enqueue over done = %v, %v", changed, err)
			}
			if c := status(); c.Status != entity.ReadinessCheckPending || c.TriggerLogin != "" {
				t.Fatalf("re-queued done check = %+v", c)
			}
		})
	}
}

func TestReadinessStore_EnqueueMissingQueuesOnlyRepositoriesWithoutARow(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repos := readinessRepos(t, db, 3)
			if _, err := store.EnqueueReadinessCheck(ctx, repos[0], "", time.Now()); err != nil {
				t.Fatal(err)
			}
			queued, err := store.EnqueueMissingReadinessChecks(ctx, repos)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(queued) != fmt.Sprint([]uint64{repos[1], repos[2]}) {
				t.Fatalf("queued = %v, want %v", queued, repos[1:])
			}
			if again, err := store.EnqueueMissingReadinessChecks(ctx, repos); err != nil || len(again) != 0 {
				t.Fatalf("second call = %v, %v; want none", again, err)
			}
			if none, err := store.EnqueueMissingReadinessChecks(ctx, nil); err != nil || len(none) != 0 {
				t.Fatalf("no ids = %v, %v", none, err)
			}
		})
	}
}

func TestReadinessStore_ClaimTakesPendingAndStaleChecksUpToTheLimit(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			emptyReadinessQueue(t, db)
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repos := readinessRepos(t, db, 4)
			t0 := time.Date(2026, 12, 13, 10, 0, 0, 123456789, time.UTC)
			stale := t0.Add(-5 * time.Minute)
			for _, id := range repos {
				if _, err := store.EnqueueReadinessCheck(ctx, id, "", stale); err != nil {
					t.Fatal(err)
				}
			}
			got, err := store.ClaimReadinessChecks(ctx, 2, t0, stale)
			if err != nil || len(got) != 2 {
				t.Fatalf("claim 2 = %+v, %v", got, err)
			}
			for _, c := range got {
				if c.Status != entity.ReadinessCheckChecking || c.Attempts != 1 || c.ClaimedAt.IsZero() || c.ClaimedAt.Location() != time.UTC {
					t.Fatalf("claimed check = %+v", c)
				}
				if !c.ClaimedAt.Equal(t0.Truncate(time.Microsecond)) {
					t.Fatalf("ClaimedAt %v must be now cut to the microsecond Postgres keeps", c.ClaimedAt)
				}
			}
			rest, err := store.ClaimReadinessChecks(ctx, 10, t0, stale)
			if err != nil || len(rest) != 2 {
				t.Fatalf("second claim = %+v, %v; want the 2 left", rest, err)
			}
			seen := map[uint64]bool{}
			for _, c := range append(got, rest...) {
				if seen[c.RepositoryID] {
					t.Fatalf("repository %d claimed twice", c.RepositoryID)
				}
				seen[c.RepositoryID] = true
			}
			if none, err := store.ClaimReadinessChecks(ctx, 10, t0, stale); err != nil || len(none) != 0 {
				t.Fatalf("nothing pending, live claims: %+v, %v", none, err)
			}
			// All claims go stale: they are taken again, with one more attempt.
			again, err := store.ClaimReadinessChecks(ctx, 10, t0.Add(10*time.Minute), t0.Add(5*time.Minute))
			if err != nil || len(again) != 4 {
				t.Fatalf("stale claims = %+v, %v", again, err)
			}
			for _, c := range again {
				if c.Attempts != 2 {
					t.Fatalf("attempts = %d, want 2", c.Attempts)
				}
			}
			if none, err := store.ClaimReadinessChecks(ctx, 0, t0, stale); err != nil || len(none) != 0 {
				t.Fatalf("limit 0: %+v, %v", none, err)
			}
		})
	}
}

func TestReadinessStore_FinishAppliesOnlyToTheSameClaim(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			emptyReadinessQueue(t, db)
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
			stale := t0.Add(-5 * time.Minute)
			_, _ = store.EnqueueReadinessCheck(ctx, repo, "ana", stale)
			claim, _ := store.ClaimReadinessChecks(ctx, 1, t0, stale)
			check := claim[0]

			// A different claim time (another replica re-claimed it): ignored.
			stolen := check
			stolen.Status = entity.ReadinessCheckDone
			if ok, err := store.FinishReadinessCheck(ctx, stolen, t0.Add(time.Minute)); err != nil || ok {
				t.Fatalf("finish with another claim = %v, %v; want ignored", ok, err)
			}

			done := check
			done.Status, done.CheckedSHA = entity.ReadinessCheckDone, "abc123"
			done.FinishedAt, done.ProtectionCheckedAt = t0.Add(3*time.Second), t0.Add(2*time.Second)
			if ok, err := store.FinishReadinessCheck(ctx, done, check.ClaimedAt); err != nil || !ok {
				t.Fatalf("finish = %v, %v", ok, err)
			}
			got, _ := store.ListReadinessChecks(ctx, []uint64{repo})
			c := got[repo]
			if c.Status != entity.ReadinessCheckDone || c.CheckedSHA != "abc123" || !c.FinishedAt.Equal(done.FinishedAt) || !c.ProtectionCheckedAt.Equal(done.ProtectionCheckedAt) || c.ErrorCode != "" || c.TriggerLogin != "ana" || c.Attempts != 1 {
				t.Fatalf("finished check = %+v", c)
			}
			// Already finished: a second finish of the same claim changes nothing.
			if ok, err := store.FinishReadinessCheck(ctx, done, check.ClaimedAt); err != nil || ok {
				t.Fatalf("second finish = %v, %v; want ignored", ok, err)
			}

			// Failed, with its error code.
			_, _ = store.EnqueueReadinessCheck(ctx, repo, "", stale)
			t1 := t0.Add(time.Hour)
			claim, _ = store.ClaimReadinessChecks(ctx, 1, t1, t1.Add(-5*time.Minute))
			failed := claim[0]
			failed.Status, failed.ErrorCode, failed.FinishedAt = entity.ReadinessCheckFailed, "github_forbidden", t1.Add(time.Second)
			if ok, err := store.FinishReadinessCheck(ctx, failed, claim[0].ClaimedAt); err != nil || !ok {
				t.Fatalf("finish failed = %v, %v", ok, err)
			}
			got, _ = store.ListReadinessChecks(ctx, []uint64{repo})
			if c := got[repo]; c.Status != entity.ReadinessCheckFailed || c.ErrorCode != "github_forbidden" {
				t.Fatalf("failed check = %+v", c)
			}

			// Handing back: pending again, claimable at once, nothing else touched.
			_, _ = store.EnqueueReadinessCheck(ctx, repo, "", t1)
			t2 := t1.Add(time.Hour)
			claim, _ = store.ClaimReadinessChecks(ctx, 1, t2, t2.Add(-5*time.Minute))
			back := claim[0]
			back.Status = entity.ReadinessCheckPending
			if ok, err := store.FinishReadinessCheck(ctx, back, claim[0].ClaimedAt); err != nil || !ok {
				t.Fatalf("hand back = %v, %v", ok, err)
			}
			got, _ = store.ListReadinessChecks(ctx, []uint64{repo})
			if c := got[repo]; c.Status != entity.ReadinessCheckPending || c.CheckedSHA != "abc123" {
				t.Fatalf("handed back check = %+v", c)
			}
			if again, _ := store.ClaimReadinessChecks(ctx, 1, t2, t2.Add(-5*time.Minute)); len(again) != 1 {
				t.Fatalf("a handed-back check must be claimable: %+v", again)
			}

			// Only done, failed and pending end a claim.
			bogus := check
			bogus.Status = entity.ReadinessCheckChecking
			if _, err := store.FinishReadinessCheck(ctx, bogus, check.ClaimedAt); err == nil {
				t.Fatal("finishing as 'checking' must be an error")
			}
		})
	}
}

func TestReadinessStore_ConcurrentClaimsAreDisjoint(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			emptyReadinessQueue(t, db)
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			const total = 40
			repos := readinessRepos(t, db, total)
			ours := map[uint64]bool{}
			for _, id := range repos {
				ours[id] = true
				if _, err := store.EnqueueReadinessCheck(ctx, id, "", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now().UTC()
			var mu sync.Mutex
			claimedBy := map[uint64]int{}
			var wg sync.WaitGroup
			for w := 0; w < 6; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						got, err := store.ClaimReadinessChecks(ctx, 3, now, now.Add(-5*time.Minute))
						if err != nil {
							t.Errorf("claim: %v", err)
							return
						}
						if len(got) == 0 {
							return
						}
						mu.Lock()
						for _, c := range got {
							if ours[c.RepositoryID] {
								claimedBy[c.RepositoryID]++
							}
						}
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			ids := make([]uint64, 0, len(claimedBy))
			for id, n := range claimedBy {
				if n != 1 {
					t.Errorf("repository %d claimed %d times", id, n)
				}
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			if len(ids) != total {
				t.Fatalf("claimed %d distinct checks, want %d", len(ids), total)
			}
		})
	}
}

func TestReadinessStore_ReviewActivityMirrorsIsBot(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			store := persistence.NewReadinessStore(db)
			prs := persistence.NewPullRequestRepository(db)
			ctx := context.Background()
			repos := readinessRepos(t, db, 4)
			since := time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)
			recent, old := since.Add(24*time.Hour), since.Add(-24*time.Hour)

			reviewID := time.Now().UnixNano() % 1_000_000_000_000
			add := func(repo uint64, login, typ string, at time.Time) {
				t.Helper()
				pr := &entity.PullRequest{RepositoryID: repo, RepositoryName: "acme/x", GitHubPRID: reviewID + 1, Number: 1, Title: "t", State: entity.PRStateOpen,
					MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "s", BaseRef: "main"}
				reviewID += 2
				if err := prs.Upsert(ctx, pr); err != nil {
					t.Fatal(err)
				}
				r := entity.PullRequestReview{GitHubReviewID: reviewID, PullRequestID: pr.ID, ReviewerLogin: login, ReviewerType: typ, State: entity.ReviewCommented, SubmittedAt: at}
				if _, err := prs.UpsertReview(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
			// repos[0]: a human only. repos[1]: bots by type, by suffix and a "User" typed like a bot
			// (the type wins). repos[2]: a bot review that is too old. repos[3]: nothing.
			add(repos[0], "bob", "User", recent)
			add(repos[1], "x[bot]", "User", recent)
			add(repos[2], "copilot", "Bot", old)
			add(repos[2], "bob", "", recent)
			got, err := store.ReviewActivitySince(ctx, repos, since)
			if err != nil {
				t.Fatal(err)
			}
			want := map[uint64]entity.ReviewActivity{
				repos[0]: {AnyReview: true},
				repos[1]: {AnyReview: true},
				repos[2]: {AnyReview: true},
				repos[3]: {},
			}
			for id, w := range want {
				if got[id] != w {
					t.Errorf("repository %d = %+v, want %+v", id, got[id], w)
				}
			}
			if len(got) != len(repos) {
				t.Fatalf("every requested repository is present: %+v", got)
			}

			add(repos[1], "copilot-pull-request-reviewer[bot]", "", recent) // suffix, type unknown
			add(repos[0], "ai", "Bot", recent)                              // type Bot
			add(repos[3], "pct_[bot]", "", recent)                          // LIKE wildcards must not matter
			add(repos[2], "bot", "", recent)                                // too short for the suffix
			got, err = store.ReviewActivitySince(ctx, repos, since)
			if err != nil {
				t.Fatal(err)
			}
			if !got[repos[1]].BotReview || !got[repos[0]].BotReview || !got[repos[3]].BotReview || got[repos[2]].BotReview {
				t.Fatalf("bot detection = %+v", got)
			}
			if empty, err := store.ReviewActivitySince(ctx, nil, since); err != nil || len(empty) != 0 {
				t.Fatalf("no ids: %+v, %v", empty, err)
			}
		})
	}
}

// A claim ends once: after it was finished, or its check re-queued, neither a second finish nor a
// hand back with the same claim may touch the row (it still carries the old claimed_at).
func TestReadinessStore_AnEndedClaimCannotBeFinishedOrHandedBackAgain(t *testing.T) {
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			emptyReadinessQueue(t, db)
			store := persistence.NewReadinessStore(db)
			ctx := context.Background()
			repo := readinessRepos(t, db, 1)[0]
			t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
			stale := t0.Add(-5 * time.Minute)
			status := func() entity.ReadinessCheckStatus {
				t.Helper()
				m, err := store.ListReadinessChecks(ctx, []uint64{repo})
				if err != nil {
					t.Fatal(err)
				}
				return m[repo].Status
			}
			claimOne := func(now time.Time) entity.ReadinessCheck {
				t.Helper()
				got, err := store.ClaimReadinessChecks(ctx, 1, now, now.Add(-5*time.Minute))
				if err != nil || len(got) != 1 {
					t.Fatalf("claim = %+v, %v", got, err)
				}
				return got[0]
			}
			_, _ = store.EnqueueReadinessCheck(ctx, repo, "", stale)
			claim := claimOne(t0)
			finished := claim
			finished.Status = entity.ReadinessCheckDone
			if ok, err := store.FinishReadinessCheck(ctx, finished, claim.ClaimedAt); err != nil || !ok {
				t.Fatalf("finish = %v, %v", ok, err)
			}

			handBack := claim
			handBack.Status = entity.ReadinessCheckPending
			if ok, err := store.FinishReadinessCheck(ctx, handBack, claim.ClaimedAt); err != nil || ok {
				t.Fatalf("hand back of a finished claim = %v, %v; want refused", ok, err)
			}
			if got := status(); got != entity.ReadinessCheckDone {
				t.Fatalf("status = %q, a refused hand back must leave it done", got)
			}

			// Re-queued while checking (its claim went stale): the old claim can neither finish nor hand back.
			_, _ = store.EnqueueReadinessCheck(ctx, repo, "", t0)
			t1 := t0.Add(time.Hour)
			second := claimOne(t1)
			if changed, err := store.EnqueueReadinessCheck(ctx, repo, "", t1.Add(time.Minute)); err != nil || !changed {
				t.Fatalf("re-queue of a stale claim = %v, %v", changed, err)
			}
			for _, st := range []entity.ReadinessCheckStatus{entity.ReadinessCheckDone, entity.ReadinessCheckFailed, entity.ReadinessCheckPending} {
				old := second
				old.Status = st
				if ok, err := store.FinishReadinessCheck(ctx, old, second.ClaimedAt); err != nil || ok {
					t.Fatalf("ending a re-queued claim as %q = %v, %v; want refused", st, ok, err)
				}
			}
			if got := status(); got != entity.ReadinessCheckPending {
				t.Fatalf("status = %q, want pending", got)
			}
		})
	}
}
