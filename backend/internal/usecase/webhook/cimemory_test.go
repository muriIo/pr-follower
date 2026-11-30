package webhook_test

import (
	"context"
	"errors"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/webhook"
)

// fakeCIMemory is a CIMemoryStore over the one repository the fixtures use: it writes the presence
// into that repository, as the database would for the next read.
type fakeCIMemory struct {
	repo   *entity.Repository
	writes int
	err    error
}

func (f *fakeCIMemory) RecordCIPresence(_ context.Context, repoID uint64, presence entity.CIPresence) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if repoID != f.repo.ID || f.repo.CIPresence == presence {
		return false, nil
	}
	f.repo.CIPresence = presence
	f.writes++
	return true, nil
}

func ciMemorySetup(presence entity.CIPresence) (*webhook.IngestUseCase, *fakeChecks, *fakeCIMemory, *fakePub) {
	repo := &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "acme/web", CIPresence: presence}
	pr := &entity.PullRequest{ID: 1, RepositoryID: 10, GitHubPRID: 501, Number: 7, State: entity.PRStateOpen, HeadSHA: "sha-1", CIStatus: entity.CIStatusNone}
	checks := newFakeChecks(pr)
	memory := &fakeCIMemory{repo: repo}
	pub := &fakePub{}
	uc := webhook.NewIngestUseCase(&fakeRepoRepo{repo: repo}, &savingPRRepo{checks: checks}, checks, pub, nil, webhook.WithCIMemory(memory))
	return uc, checks, memory, pub
}

func learnedEvents(pub *fakePub) []entity.ActivityEvent {
	var out []entity.ActivityEvent
	for _, e := range pub.events {
		if e.Type == "repository.ci_learned" {
			out = append(out, e)
		}
	}
	return out
}

func TestIngestCheckRunEvent_TheFirstCheckOfAPRTeachesThatTheRepositoryHasCI(t *testing.T) {
	t.Parallel()
	uc, _, memory, pub := ciMemorySetup(entity.CIPresenceUnknown)

	if err := uc.IngestCheckRunEvent(context.Background(), run(1, "queued", "")); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if memory.repo.CIPresence != entity.CIPresencePresent {
		t.Fatalf("presence = %q, want present", memory.repo.CIPresence)
	}
	learned := learnedEvents(pub)
	if len(learned) != 1 {
		t.Fatalf("want one repository.ci_learned event, got %d", len(learned))
	}
	ev := learned[0]
	if ev.RepositoryID != 10 || ev.RepositoryName != "acme/web" || ev.Params["status"] != "present" || ev.Params["pr"] != "7" {
		t.Fatalf("event = %+v", ev)
	}
	// Not about one PR: the notifier, which only looks at PR activity, has nothing to say about it.
	if ev.PullRequestID != 0 {
		t.Fatalf("the event is about the repository, got pull_request_id %d", ev.PullRequestID)
	}
}

func TestIngestCheckRunEvent_RedeliverAndLaterChecksDoNotRelearnWhatIsKnown(t *testing.T) {
	t.Parallel()
	uc, _, memory, pub := ciMemorySetup(entity.CIPresenceUnknown)
	ctx := context.Background()

	_ = uc.IngestCheckRunEvent(ctx, run(1, "queued", ""))
	_ = uc.IngestCheckRunEvent(ctx, run(1, "queued", "")) // redelivery
	_ = uc.IngestCheckRunEvent(ctx, run(1, "completed", "success"))
	_ = uc.IngestCheckRunEvent(ctx, run(2, "completed", "failure"))

	if memory.writes != 1 || len(learnedEvents(pub)) != 1 {
		t.Fatalf("learned once: writes = %d, events = %d", memory.writes, len(learnedEvents(pub)))
	}
}

func TestIngestCheckRunEvent_ACheckOnACommitNoOpenPRHasTeachesNothing(t *testing.T) {
	t.Parallel()
	uc, _, memory, pub := ciMemorySetup(entity.CIPresenceUnknown)

	p := run(1, "completed", "success")
	p.HeadSHA = "sha-of-main" // CI on the default branch says nothing about CI on PRs
	if err := uc.IngestCheckRunEvent(context.Background(), p); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if memory.writes != 0 || len(learnedEvents(pub)) != 0 {
		t.Fatalf("learned from a commit no PR is at: writes = %d", memory.writes)
	}
}

func TestIngestStatusEvent_ALegacyStatusTeachesThatTheRepositoryHasCI(t *testing.T) {
	t.Parallel()
	uc, _, memory, _ := ciMemorySetup(entity.CIPresenceAbsent)

	err := uc.IngestStatusEvent(context.Background(), webhook.StatusEventPayload{
		StatusID: 1, GitHubRepoID: 9001, SHA: "sha-1", Context: "continuous-integration/jenkins/pr-merge", State: "pending",
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if memory.repo.CIPresence != entity.CIPresencePresent {
		t.Fatalf("a repository thought to have no CI that reports one has CI: presence = %q", memory.repo.CIPresence)
	}
}

func TestIngestPullRequestEvent_AMergeWithoutAnyCheckTeachesThatTheRepositoryHasNoCI(t *testing.T) {
	t.Parallel()
	repo := &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "acme/web", CIPresence: entity.CIPresencePresent}
	memory := &fakeCIMemory{repo: repo}
	pub := &fakePub{}
	prs := &fakePRRepo{}
	uc := webhook.NewIngestUseCase(&fakeRepoRepo{repo: repo}, prs, newFakeChecks(), pub, nil, webhook.WithCIMemory(memory))
	ctx := context.Background()

	if err := uc.IngestPullRequestEvent(ctx, prEvent("opened", "sha-1")); err != nil {
		t.Fatalf("opened: %v", err)
	}
	if repo.CIPresence != entity.CIPresencePresent {
		t.Fatalf("an open PR with no check yet teaches nothing: presence = %q", repo.CIPresence)
	}
	merged := prEvent("closed", "sha-1", func(p *webhook.PullRequestEventPayload) { p.State, p.Merged = entity.PRStateClosed, true })
	if err := uc.IngestPullRequestEvent(ctx, merged); err != nil {
		t.Fatalf("merged: %v", err)
	}
	if repo.CIPresence != entity.CIPresenceAbsent {
		t.Fatalf("presence = %q, want absent", repo.CIPresence)
	}
	learned := learnedEvents(pub)
	if len(learned) != 1 || learned[0].Params["status"] != "absent" || learned[0].Params["pr"] != "7" {
		t.Fatalf("want one absent event about #7, got %+v", learned)
	}
}

func TestIngestPullRequestEvent_AClosedPRWithoutChecksTeachesNothing(t *testing.T) {
	t.Parallel()
	repo := &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "acme/web", CIPresence: entity.CIPresencePresent}
	memory := &fakeCIMemory{repo: repo}
	uc := webhook.NewIngestUseCase(&fakeRepoRepo{repo: repo}, &fakePRRepo{}, newFakeChecks(), &fakePub{}, nil, webhook.WithCIMemory(memory))

	closed := prEvent("closed", "sha-1", func(p *webhook.PullRequestEventPayload) { p.State = entity.PRStateClosed })
	if err := uc.IngestPullRequestEvent(context.Background(), closed); err != nil {
		t.Fatalf("closed: %v", err)
	}
	if memory.writes != 0 {
		t.Fatalf("closing without merging may be before CI started: presence = %q", repo.CIPresence)
	}
}

// A check can arrive before the pull_request webhook of its commit: the PR then starts with that CI,
// and teaches the same thing the check would have.
func TestIngestPullRequestEvent_APRWhoseChecksAlreadyReportedTeachesThatTheRepositoryHasCI(t *testing.T) {
	t.Parallel()
	repo := &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "acme/web"}
	memory := &fakeCIMemory{repo: repo}
	checks := newFakeChecks()
	checks.runs[1] = entity.CheckRun{ID: 1, RepositoryID: 10, HeadSHA: "sha-1", Name: "test", Status: "in_progress"}
	uc := webhook.NewIngestUseCase(&fakeRepoRepo{repo: repo}, &fakePRRepo{}, checks, &fakePub{}, nil, webhook.WithCIMemory(memory))

	if err := uc.IngestPullRequestEvent(context.Background(), prEvent("opened", "sha-1")); err != nil {
		t.Fatalf("opened: %v", err)
	}
	if repo.CIPresence != entity.CIPresencePresent {
		t.Fatalf("presence = %q, want present", repo.CIPresence)
	}
}

// A memory that could not be written fails the delivery, so GitHub's redelivery learns it again.
func TestIngestCheckRunEvent_AFailedMemoryWriteFailsTheDelivery(t *testing.T) {
	t.Parallel()
	uc, _, memory, _ := ciMemorySetup(entity.CIPresenceUnknown)
	boom := errors.New("db down")
	memory.err = boom

	if err := uc.IngestCheckRunEvent(context.Background(), run(1, "queued", "")); !errors.Is(err, boom) {
		t.Fatalf("expected the store error, got %v", err)
	}
}
