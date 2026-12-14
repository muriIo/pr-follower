package botfindings_test

import (
	"context"
	"errors"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/botfindings"
)

type fakeTokens struct{ err error }

func (f fakeTokens) AccessToken(context.Context, uint64) (string, error) { return "ghu_user", f.err }

type fakeThreads struct {
	calls int
	list  entity.ReviewThreadList
	err   error
}

func (f *fakeThreads) ListReviewThreads(_ context.Context, token, owner, name string, number int) (entity.ReviewThreadList, error) {
	f.calls++
	if token != "ghu_user" || owner != "acme" || name != "web" || number != 7 {
		return entity.ReviewThreadList{}, entity.ErrNotFound
	}
	return f.list, f.err
}

type fakeRepos struct {
	followed []entity.Repository
	err      error
}

func (f fakeRepos) ListFollowedByUser(context.Context, uint64) ([]entity.Repository, error) {
	return f.followed, f.err
}

var user = entity.User{ID: 1, Login: "octocat", Teams: []string{"@acme/web"}}

var repo = entity.Repository{ID: 10, Owner: "acme", Name: "web", FullName: "acme/web", CachedCodeownersRules: []entity.CodeownerRule{
	{Pattern: "*", Owners: []string{"@acme/platform"}},
	{Pattern: "/src/app/", Owners: []string{"@acme/web"}},
}}

func botThread(path string, line int) entity.ReviewThread {
	return entity.ReviewThread{AuthorLogin: "coderabbitai", AuthorType: "Bot", Body: "Fix it.", Path: path, Line: line, CommentCount: 1}
}

func TestList_CondensesBotThreadsAndFlagsTheReadersFiles(t *testing.T) {
	t.Parallel()
	gh := &fakeThreads{list: entity.ReviewThreadList{Total: 3, Threads: []entity.ReviewThread{
		botThread("README.md", 1),
		botThread("src/app/main.ts", 4),
		{AuthorLogin: "bia", AuthorType: "User", Body: "Looks off.", Path: "src/app/main.ts", Line: 9, CommentCount: 1},
	}}}
	uc := botfindings.NewUseCase(fakeTokens{}, gh, fakeRepos{followed: []entity.Repository{repo}})

	got, err := uc.List(context.Background(), user, "ACME/web", 7)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got.Findings) != 2 || got.Findings[0].Path != "src/app/main.ts" || !got.Findings[0].Owned || got.Findings[1].Owned {
		t.Fatalf("findings = %+v, want the bot's two, the reader's file first", got.Findings)
	}
	if got.Truncated {
		t.Fatalf("Truncated = true with every thread read")
	}
}

func TestList_SaysWhenGitHubHeldBackThreads(t *testing.T) {
	t.Parallel()
	gh := &fakeThreads{list: entity.ReviewThreadList{Total: 130, Threads: []entity.ReviewThread{botThread("a.go", 1)}}}
	got, err := botfindings.NewUseCase(fakeTokens{}, gh, fakeRepos{followed: []entity.Repository{repo}}).List(context.Background(), user, "acme/web", 7)
	if err != nil || !got.Truncated || got.ThreadsTotal != 130 {
		t.Fatalf("got %+v, %v; want truncated with 130 threads in all", got, err)
	}
}

func TestList_NoBotThreadsIsAnEmptyList(t *testing.T) {
	t.Parallel()
	got, err := botfindings.NewUseCase(fakeTokens{}, &fakeThreads{}, fakeRepos{followed: []entity.Repository{repo}}).List(context.Background(), user, "acme/web", 7)
	if err != nil || got.Findings == nil || len(got.Findings) != 0 {
		t.Fatalf("got %#v, %v; want an empty, non-nil list", got.Findings, err)
	}
}

func TestList_OnlyForFollowersAndValidNumbers(t *testing.T) {
	t.Parallel()
	gh := &fakeThreads{}
	uc := botfindings.NewUseCase(fakeTokens{}, gh, fakeRepos{followed: []entity.Repository{repo}})
	if _, err := uc.List(context.Background(), user, "acme/other", 7); !errors.Is(err, entity.ErrNotFound) {
		t.Errorf("a repository the user does not follow: err = %v, want ErrNotFound", err)
	}
	if _, err := uc.List(context.Background(), user, "acme/web", 0); !errors.Is(err, entity.ErrInvalidInput) {
		t.Errorf("number 0: err = %v, want ErrInvalidInput", err)
	}
	if gh.calls != 0 {
		t.Errorf("GitHub called %d times, want none", gh.calls)
	}
}

func TestList_PassesFailuresThrough(t *testing.T) {
	t.Parallel()
	follows := fakeRepos{followed: []entity.Repository{repo}}
	if _, err := botfindings.NewUseCase(fakeTokens{err: entity.ErrGitHubTokenExpired}, &fakeThreads{}, follows).List(context.Background(), user, "acme/web", 7); !errors.Is(err, entity.ErrGitHubTokenExpired) {
		t.Errorf("token: err = %v", err)
	}
	gh := &fakeThreads{err: &entity.RateLimitedError{}}
	if _, err := botfindings.NewUseCase(fakeTokens{}, gh, follows).List(context.Background(), user, "acme/web", 7); !errors.Is(err, entity.ErrRateLimited) {
		t.Errorf("github: err = %v", err)
	}
	boom := errors.New("db down")
	if _, err := botfindings.NewUseCase(fakeTokens{}, &fakeThreads{}, fakeRepos{err: boom}).List(context.Background(), user, "acme/web", 7); !errors.Is(err, boom) {
		t.Errorf("follows: err = %v", err)
	}
}

func TestList_HonorsCanceledContext(t *testing.T) {
	t.Parallel()
	gh := &fakeThreads{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := botfindings.NewUseCase(fakeTokens{}, gh, fakeRepos{followed: []entity.Repository{repo}}).List(ctx, user, "acme/web", 7); !errors.Is(err, context.Canceled) || gh.calls != 0 {
		t.Fatalf("err = %v, calls = %d; want context.Canceled before any call", err, gh.calls)
	}
}
