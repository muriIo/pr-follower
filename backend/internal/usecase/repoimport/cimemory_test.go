package repoimport_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/repoimport"
)

type fakeCIMemory struct {
	mu       sync.Mutex
	presence map[uint64]entity.CIPresence
	err      error
}

func (f *fakeCIMemory) RecordCIPresence(_ context.Context, repoID uint64, p entity.CIPresence) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if f.presence[repoID] == p {
		return false, nil
	}
	f.presence[repoID] = p
	return true, nil
}

func ciMemoryImport(api *fakeUserAPI, memory *fakeCIMemory) (*repoimport.UseCase, *fakeEvents) {
	events := &fakeEvents{}
	uc := repoimport.NewUseCase(fakeTokens{}, api, newFakeRepos(), newFakePRs(), newFakeChecks(), fakeUsers{}, events, nil, nil,
		repoimport.WithCIMemory(memory))
	return uc, events
}

func backfillAPI() *fakeUserAPI {
	_, api, _, _, _, _ := setupBackfill()
	return api
}

// Following a repository whose open PRs already report checks teaches at once that it has CI, so its
// next PR waits for CI from the start. The import announces only the follow, as before.
func TestImport_OpenPRsWithChecksTeachThatTheRepositoryHasCI(t *testing.T) {
	t.Parallel()
	api := backfillAPI()
	twoOpenPRs(api)
	memory := &fakeCIMemory{presence: map[uint64]entity.CIPresence{}}
	uc, events := ciMemoryImport(api, memory)

	repo, err := uc.Import(context.Background(), userID, 20, 200)
	if err != nil {
		t.Fatalf("Import() error: %v", err)
	}
	if got := memory.presence[repo.ID]; got != entity.CIPresencePresent {
		t.Fatalf("presence = %q, want present", got)
	}
	if len(events.events) != 1 || events.events[0].Type != "repository.followed" {
		t.Fatalf("the import still announces only the follow: %+v", events.events)
	}
}

// Open PRs without checks teach nothing: their CI may not have started.
func TestImport_OpenPRsWithoutChecksTeachNothing(t *testing.T) {
	t.Parallel()
	api := backfillAPI()
	twoOpenPRs(api)
	api.checkRuns = nil
	memory := &fakeCIMemory{presence: map[uint64]entity.CIPresence{}}
	uc, _ := ciMemoryImport(api, memory)

	if _, err := uc.Import(context.Background(), userID, 20, 200); err != nil {
		t.Fatalf("Import() error: %v", err)
	}
	if len(memory.presence) != 0 {
		t.Fatalf("learned from PRs with no check: %+v", memory.presence)
	}
}

func TestImport_AFailedMemoryWriteFailsTheImport(t *testing.T) {
	t.Parallel()
	api := backfillAPI()
	twoOpenPRs(api)
	boom := errors.New("db down")
	uc, _ := ciMemoryImport(api, &fakeCIMemory{presence: map[uint64]entity.CIPresence{}, err: boom})

	if _, err := uc.Import(context.Background(), userID, 20, 200); !errors.Is(err, boom) {
		t.Fatalf("expected the store error, got %v", err)
	}
}
