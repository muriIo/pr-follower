package webhook

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
)

// WithCIMemory has the PRs' CI teach their repository whether it runs CI (entity.LearnCIPresence),
// so a PR whose CI has not started yet is not taken for one that has none.
func WithCIMemory(store port.CIMemoryStore) IngestOption {
	return func(uc *IngestUseCase) { uc.ciMemory = store }
}

// learnCI records what PR #number's CI teaches about the repository and publishes
// "repository.ci_learned" only when the repository's memory changed. It converges: what is already
// known is neither written nor announced again. Without a store it learns nothing.
func (uc *IngestUseCase) learnCI(ctx context.Context, repo *entity.Repository, ci entity.CIStatus, merged bool, number int) error {
	if uc.ciMemory == nil {
		return nil
	}
	presence, learns := entity.LearnCIPresence(ci, merged)
	if !learns || presence == repo.CIPresence {
		return nil
	}
	changed, err := uc.ciMemory.RecordCIPresence(ctx, repo.ID, presence)
	if err != nil {
		return err
	}
	repo.CIPresence = presence
	if !changed {
		return nil // another delivery or replica learned it first and announced it
	}
	return uc.pub.Publish(ctx, entity.ActivityEvent{
		ID:             fmt.Sprintf("ci-memory-%d-%s-%d", repo.ID, presence, time.Now().UnixNano()),
		Type:           "repository.ci_learned",
		RepositoryID:   repo.ID,
		RepositoryName: repo.FullName,
		Params:         map[string]string{"status": string(presence), "pr": strconv.Itoa(number)},
		OccurredAt:     time.Now().UTC(),
	})
}
