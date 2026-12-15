package repoimport_test

import (
	"context"
	"errors"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/repoimport"
)

type readinessRequest struct {
	repoID  uint64
	trigger string
}

type fakeReadiness struct {
	requests []readinessRequest
	err      error
}

func (f *fakeReadiness) RequestReadinessCheck(_ context.Context, repositoryID uint64, trigger string) error {
	f.requests = append(f.requests, readinessRequest{repositoryID, trigger})
	return f.err
}

func (f *fakeReadiness) EnsureReadinessChecks(context.Context, []uint64) error { return nil }

func TestImport_QueuesAReadinessCheckOnceTheFollowIsSaved(t *testing.T) {
	t.Parallel()
	readiness := &fakeReadiness{}
	uc, _, _, _, _, _ := setupBackfill(repoimport.WithReadinessRequester(readiness))
	repo, err := uc.Import(context.Background(), userID, 20, 201)
	if err != nil {
		t.Fatal(err)
	}
	if len(readiness.requests) != 1 || readiness.requests[0] != (readinessRequest{repo.ID, ""}) {
		t.Fatalf("expected one anonymous check for the imported repository, got %+v", readiness.requests)
	}
}

func TestImport_ReadinessNeverFailsTheImportAndIsSkippedWhenTheFollowFails(t *testing.T) {
	t.Parallel()
	readiness := &fakeReadiness{err: errors.New("queue down")}
	uc, api, _, _, _, _ := setupBackfill(repoimport.WithReadinessRequester(readiness))
	if _, err := uc.Import(context.Background(), userID, 20, 201); err != nil {
		t.Fatalf("a readiness failure must not fail the import: %v", err)
	}

	readiness.requests = nil
	api.prsErr = errors.New("github is down")
	if _, err := uc.Import(context.Background(), userID, 20, 200); err == nil {
		t.Fatal("the backfill failure still fails the import")
	}
	if len(readiness.requests) != 0 {
		t.Fatalf("an unfollowed repository is not queued: %+v", readiness.requests)
	}
}

func TestResync_QueuesAReadinessCheckForEachRepositoryBroughtInLine(t *testing.T) {
	t.Parallel()
	readiness := &fakeReadiness{}
	uc, api, _, _, _, _ := setupBackfill(repoimport.WithReadinessRequester(readiness))
	twoOpenPRs(api)
	api.openPRs["acme/api"] = nil
	ctx := context.Background()
	web, err := uc.Import(ctx, userID, 20, 200)
	if err != nil {
		t.Fatal(err)
	}
	apiRepo, err := uc.Import(ctx, userID, 20, 201)
	if err != nil {
		t.Fatal(err)
	}
	readiness.requests = nil

	if _, err := uc.Resync(ctx, userID); err != nil {
		t.Fatal(err)
	}
	got := map[readinessRequest]int{}
	for _, r := range readiness.requests {
		got[r]++
	}
	if len(got) != 2 || got[readinessRequest{web.ID, ""}] != 1 || got[readinessRequest{apiRepo.ID, ""}] != 1 {
		t.Fatalf("expected one anonymous request per repository, got %+v", readiness.requests)
	}

	// A repository that failed is not queued; one failing queue does not fail the sync.
	readiness.requests, readiness.err = nil, errors.New("queue down")
	api.listPRsErr = map[string]error{"acme/api": entity.ErrNotFound}
	res, err := uc.Resync(ctx, userID)
	if err != nil || len(res.Failed) != 1 {
		t.Fatalf("err=%v failed=%+v", err, res.Failed)
	}
	if len(readiness.requests) != 1 || readiness.requests[0].repoID != web.ID {
		t.Fatalf("only the repository that synced is queued, got %+v", readiness.requests)
	}
}
