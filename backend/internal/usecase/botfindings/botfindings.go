// Package botfindings lists what review bots flagged on a PR, condensed for the reviewer and
// scoped to the files they own first. Threads are read from GitHub with the reader's own token
// when the drawer opens and never stored: their resolution changes without a new commit.
package botfindings

import (
	"context"
	"strings"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// Result is a PR's bot findings for one reader.
type Result struct {
	Findings []entity.BotFinding `json:"findings"`
	// ThreadsTotal counts every review thread on the PR; Truncated is true when GitHub's page
	// did not hold them all, so findings beyond it are missing.
	ThreadsTotal int  `json:"threads_total"`
	Truncated    bool `json:"truncated"`
}

type UseCase struct {
	tokens  port.UserTokenSource
	threads port.ReviewThreadsReader
	follows port.FollowedRepositories
}

func NewUseCase(tokens port.UserTokenSource, threads port.ReviewThreadsReader, follows port.FollowedRepositories) *UseCase {
	return &UseCase{tokens: tokens, threads: threads, follows: follows}
}

// List returns the bot findings of PR #number of a repository the user follows (entity.ErrNotFound
// otherwise): open ones on the user's CODEOWNERS files first.
func (uc *UseCase) List(ctx context.Context, user entity.User, fullName string, number int) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, context.Cause(ctx)
	}
	if number <= 0 {
		return Result{}, entity.ErrInvalidInput
	}
	followed, err := uc.follows.ListFollowedByUser(ctx, user.ID)
	if err != nil {
		return Result{}, err
	}
	var repo *entity.Repository
	for i := range followed {
		if strings.EqualFold(followed[i].FullName, fullName) {
			repo = &followed[i]
			break
		}
	}
	if repo == nil {
		return Result{}, entity.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return Result{}, context.Cause(ctx)
	}
	token, err := uc.tokens.AccessToken(ctx, user.ID)
	if err != nil {
		return Result{}, err
	}
	list, err := uc.threads.ListReviewThreads(ctx, token, repo.Owner, repo.Name, number)
	if err != nil {
		return Result{}, err
	}
	owned := ownedPaths(list.Threads, repo.CachedCodeownersRules, user)
	return Result{
		Findings:     service.BotFindings(list.Threads, func(path string) bool { return owned[path] }),
		ThreadsTotal: list.Total,
		Truncated:    list.Total > len(list.Threads),
	}, nil
}

// ownedPaths is which of the threads' files the user owns through CODEOWNERS.
func ownedPaths(threads []entity.ReviewThread, rules []entity.CodeownerRule, user entity.User) map[string]bool {
	files := make([]entity.ChangedFile, 0, len(threads))
	for _, th := range threads {
		files = append(files, entity.ChangedFile{Path: th.Path})
	}
	owned := map[string]bool{}
	for _, f := range service.EvaluateCodeownersForUser(rules, files, user).OwnedFiles {
		owned[f.Path] = true
	}
	return owned
}
