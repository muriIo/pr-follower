package persistence_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/crypto"
	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/database"
)

func openInMemoryTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := database.Connect(context.Background(), database.Options{
		DSN:          "sqlite://:memory:",
		MaxOpenConns: 1,
		MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("failed to open and migrate sqlite in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func testCipher(t *testing.T) *crypto.AESGCMCipher {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	c, err := crypto.NewAESGCMCipher(key)
	if err != nil {
		t.Fatalf("NewAESGCMCipher() error: %v", err)
	}
	return c
}

func TestSqlcRepositories_FullLifecycleAndMappings(t *testing.T) {
	t.Parallel()

	db := openInMemoryTestDB(t)
	ctx := context.Background()

	userRepo := persistence.NewUserRepository(db, testCipher(t))
	repoRepo := persistence.NewRepositoryRepository(db)
	prRepo := persistence.NewPullRequestRepository(db)

	// 1. User Upsert & Fetch
	user := &entity.User{
		GitHubID:  1001,
		Login:     "murilo",
		Name:      "Murilo",
		AvatarURL: "https://avatars.githubusercontent.com/u/1001",
		Teams:     []string{"@arvore/frontend", "@arvore/platform"},
	}
	if err := userRepo.Upsert(ctx, user); err != nil {
		t.Fatalf("userRepo.Upsert() error: %v", err)
	}
	if user.ID == 0 {
		t.Fatal("expected user.ID to be populated")
	}

	gotUserByID, err := userRepo.GetByID(ctx, user.ID)
	if err != nil || gotUserByID.Login != "murilo" {
		t.Fatalf("userRepo.GetByID() = %#v, err = %v", gotUserByID, err)
	}

	gotUser, err := userRepo.GetByGitHubID(ctx, 1001)
	if err != nil || gotUser.Login != "murilo" || len(gotUser.Teams) != 2 {
		t.Fatalf("GetByGitHubID() = %#v, err = %v", gotUser, err)
	}

	if _, err := userRepo.GetByID(ctx, 99999); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing user, got %v", err)
	}

	// 2. Repository Upsert, Follow & Fetch
	repo := &entity.Repository{
		GitHubRepoID:  5001,
		Owner:         "arvore",
		Name:          "hive-web",
		FullName:      "arvore/hive-web",
		DefaultBranch: "main",
		CachedCodeownersRules: []entity.CodeownerRule{
			{Pattern: "/src/app/", Owners: []string{"@murilo"}},
		},
	}
	if err := repoRepo.Upsert(ctx, repo); err != nil {
		t.Fatalf("repoRepo.Upsert() error: %v", err)
	}

	if gotRepo, err := repoRepo.GetByID(ctx, repo.ID); err != nil || gotRepo.FullName != "arvore/hive-web" {
		t.Fatalf("repoRepo.GetByID() = %#v, err = %v", gotRepo, err)
	}
	if gotRepoGH, err := repoRepo.GetByGitHubRepoID(ctx, 5001); err != nil || gotRepoGH.Name != "hive-web" {
		t.Fatalf("repoRepo.GetByGitHubRepoID() = %#v, err = %v", gotRepoGH, err)
	}

	if err := repoRepo.SetUserFollow(ctx, user.ID, repo.ID, true); err != nil {
		t.Fatalf("SetUserFollow(true) error: %v", err)
	}

	followed, err := repoRepo.ListFollowedByUser(ctx, user.ID)
	if err != nil || len(followed) != 1 || followed[0].FullName != "arvore/hive-web" {
		t.Fatalf("ListFollowedByUser() = %#v, err = %v", followed, err)
	}

	// 3. PullRequest Upsert, Analysis & UserPRState
	pr := &entity.PullRequest{
		RepositoryID:   repo.ID,
		RepositoryName: repo.FullName,
		GitHubPRID:     90001,
		Number:         42,
		Title:          "chore(deps): bump vitest from 2.1.0 to 2.1.1",
		AuthorLogin:    "dependabot[bot]",
		HTMLURL:        "https://github.com/arvore/hive-web/pull/42",
		IsDependabot:   true,
		State:          entity.PRStateOpen,
		MergeableState: entity.MergeableStateClean,
		CIStatus:       entity.CIStatusSuccess,
		HeadSHA:        "sha-42",
		BaseRef:        "main",
	}
	if err := prRepo.Upsert(ctx, pr); err != nil {
		t.Fatalf("prRepo.Upsert() error: %v", err)
	}

	if gotPR, err := prRepo.GetByID(ctx, pr.ID); err != nil || gotPR.Number != 42 {
		t.Fatalf("prRepo.GetByID() = %#v, err = %v", gotPR, err)
	}
	if gotPRByNum, err := prRepo.GetByRepoAndNumber(ctx, repo.ID, 42); err != nil || gotPRByNum.ID != pr.ID {
		t.Fatalf("prRepo.GetByRepoAndNumber() = %#v, err = %v", gotPRByNum, err)
	}

	openPRs, err := prRepo.ListOpenByRepoIDs(ctx, []uint64{repo.ID})
	if err != nil || len(openPRs) != 1 || openPRs[0].Number != 42 {
		t.Fatalf("ListOpenByRepoIDs() = %#v, err = %v", openPRs, err)
	}

	analysis := &entity.DependabotAnalysis{
		PullRequestID:     pr.ID,
		HeadSHA:           "sha-42",
		Ecosystem:         "npm",
		PackageName:       "vitest",
		FromVersion:       "2.1.0",
		ToVersion:         "2.1.1",
		SemverBumpType:    entity.SemverBumpPatch,
		IsDirectDep:       true,
		DepScope:          entity.DependencyScopeDev,
		RiskVerdict:       entity.RiskVerdictLow,
		RiskScore:         12,
		VerdictSummaryKey: "dependabot.verdict.low.dev_safe",
		DependencyPathGraph: []entity.DependencyNode{
			{Name: "hive-web", Version: "root", Scope: entity.DependencyScopeProd},
			{Name: "vitest", Version: "2.1.1", Scope: entity.DependencyScopeDev},
		},
	}
	if err := prRepo.SaveAnalysis(ctx, analysis); err != nil {
		t.Fatalf("SaveAnalysis() error: %v", err)
	}

	gotAnalysis, err := prRepo.GetAnalysisByPRAndSHA(ctx, pr.ID, "sha-42")
	if err != nil || gotAnalysis.PackageName != "vitest" || len(gotAnalysis.DependencyPathGraph) != 2 {
		t.Fatalf("GetAnalysisByPRAndSHA() = %#v, err = %v", gotAnalysis, err)
	}

	state := &entity.UserPRState{
		PullRequestID:         pr.ID,
		UserID:                user.ID,
		TurnState:             entity.TurnStateSnoozed,
		SnoozedUntilCondition: entity.SnoozeConditionNextCommit,
		SnoozedAtSHA:          "sha-42",
		OwnedFilesChanged: []entity.ChangedFile{
			{Path: "src/app/app.ts", Additions: 4},
		},
	}
	if err := prRepo.UpsertUserPRState(ctx, state); err != nil {
		t.Fatalf("UpsertUserPRState() error: %v", err)
	}

	if gotState, err := prRepo.GetUserPRState(ctx, pr.ID, user.ID); err != nil || gotState.TurnState != entity.TurnStateSnoozed {
		t.Fatalf("GetUserPRState() = %#v, err = %v", gotState, err)
	}

	stateMap, err := prRepo.ListUserPRStates(ctx, user.ID, []uint64{pr.ID})
	if err != nil || stateMap[pr.ID].TurnState != entity.TurnStateSnoozed || len(stateMap[pr.ID].OwnedFilesChanged) != 1 {
		t.Fatalf("ListUserPRStates() = %#v, err = %v", stateMap, err)
	}

	if err := repoRepo.SetUserFollow(ctx, user.ID, repo.ID, false); err != nil {
		t.Fatalf("SetUserFollow(false) error: %v", err)
	}
}

func TestUserRepository_EncryptsGitHubTokensAtRest(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repo := persistence.NewUserRepository(db, testCipher(t))

	accessExp := time.Unix(1_800_000_000, 0).UTC()
	refreshExp := time.Unix(1_810_000_000, 0).UTC()
	user := &entity.User{
		GitHubID: 42,
		Login:    "octo",
		GitHubToken: entity.OAuthToken{
			AccessToken:           "ghu_access",
			RefreshToken:          "ghr_refresh",
			AccessTokenExpiresAt:  accessExp,
			RefreshTokenExpiresAt: refreshExp,
		},
	}
	if err := repo.Upsert(ctx, user); err != nil {
		t.Fatalf("Upsert() error: %v", err)
	}

	var storedAccess, storedRefresh string
	if err := db.QueryRowContext(ctx, "SELECT encrypted_token, encrypted_refresh_token FROM users WHERE id = $1", user.ID).
		Scan(&storedAccess, &storedRefresh); err != nil {
		t.Fatalf("raw select error: %v", err)
	}
	if storedAccess == "" || strings.Contains(storedAccess, "ghu_access") || strings.Contains(storedRefresh, "ghr_refresh") {
		t.Fatalf("tokens not encrypted at rest: access=%q refresh=%q", storedAccess, storedRefresh)
	}

	got, err := repo.GetByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetByID() error: %v", err)
	}
	if got.GitHubToken.AccessToken != "ghu_access" || got.GitHubToken.RefreshToken != "ghr_refresh" ||
		!got.GitHubToken.AccessTokenExpiresAt.Equal(accessExp) || !got.GitHubToken.RefreshTokenExpiresAt.Equal(refreshExp) {
		t.Fatalf("token round trip mismatch: %#v", got.GitHubToken)
	}

	noExpiry := &entity.User{GitHubID: 43, Login: "plain"}
	if err := repo.Upsert(ctx, noExpiry); err != nil {
		t.Fatalf("Upsert() error: %v", err)
	}
	gotPlain, _ := repo.GetByGitHubID(ctx, 43)
	if !gotPlain.GitHubToken.AccessTokenExpiresAt.IsZero() || gotPlain.GitHubToken.AccessToken != "" {
		t.Fatalf("expected zero token, got %#v", gotPlain.GitHubToken)
	}
}

func TestUserRepository_UndecryptableTokenIsDropped(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()

	if err := persistence.NewUserRepository(db, testCipher(t)).Upsert(ctx, &entity.User{
		GitHubID: 7, Login: "rotated", GitHubToken: entity.OAuthToken{AccessToken: "ghu_old", RefreshToken: "ghr_old"},
	}); err != nil {
		t.Fatalf("Upsert() error: %v", err)
	}

	// A new key (e.g. TOKEN_ENCRYPTION_KEY rotated) cannot read old tokens: the user must sign in again.
	got, err := persistence.NewUserRepository(db, testCipher(t)).GetByGitHubID(ctx, 7)
	if err != nil {
		t.Fatalf("GetByGitHubID() error: %v", err)
	}
	if got.GitHubToken.AccessToken != "" || got.GitHubToken.RefreshToken != "" {
		t.Fatalf("expected undecryptable tokens to be dropped, got %#v", got.GitHubToken)
	}
}

func TestSessionRepository_Lifecycle(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()

	user := &entity.User{GitHubID: 99, Login: "sess"}
	if err := persistence.NewUserRepository(db, testCipher(t)).Upsert(ctx, user); err != nil {
		t.Fatalf("Upsert() error: %v", err)
	}

	sessions := persistence.NewSessionRepository(db)
	expires := time.Unix(1_800_000_000, 0).UTC()
	if err := sessions.Create(ctx, &entity.Session{TokenHash: "hash-1", UserID: user.ID, ExpiresAt: expires}); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	got, err := sessions.GetByTokenHash(ctx, "hash-1")
	if err != nil {
		t.Fatalf("GetByTokenHash() error: %v", err)
	}
	if got.UserID != user.ID || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("unexpected session: %#v", got)
	}

	if _, err := sessions.GetByTokenHash(ctx, "missing"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := sessions.Create(ctx, &entity.Session{TokenHash: "hash-old", UserID: user.ID, ExpiresAt: expires.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if n, err := sessions.DeleteExpired(ctx, expires.Add(-time.Minute)); err != nil || n != 1 {
		t.Fatalf("DeleteExpired() = %d, %v; want the one expired session", n, err)
	}
	if _, err := sessions.GetByTokenHash(ctx, "hash-old"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("expired session still there: %v", err)
	}

	if err := sessions.Delete(ctx, "hash-1"); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}
	if _, err := sessions.GetByTokenHash(ctx, "hash-1"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := sessions.Create(canceled, &entity.Session{TokenHash: "h", UserID: user.ID, ExpiresAt: expires}); err == nil {
		t.Fatal("expected canceled context to abort Create")
	}
	if _, err := sessions.GetByTokenHash(canceled, "h"); err == nil {
		t.Fatal("expected canceled context to abort GetByTokenHash")
	}
	if err := sessions.Delete(canceled, "h"); err == nil {
		t.Fatal("expected canceled context to abort Delete")
	}
}

func TestRepositoryRepository_AccessTracking(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)

	web := &entity.Repository{GitHubRepoID: 900, InstallationID: 20, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	api := &entity.Repository{GitHubRepoID: 901, InstallationID: 20, Owner: "acme", Name: "api", FullName: "acme/api", DefaultBranch: "main"}
	other := &entity.Repository{GitHubRepoID: 100, InstallationID: 10, Owner: "octo", Name: "x", FullName: "octo/x", DefaultBranch: "main"}
	for _, r := range []*entity.Repository{web, api, other} {
		if err := repos.Upsert(ctx, r); err != nil {
			t.Fatalf("Upsert(%s) error: %v", r.FullName, err)
		}
	}

	got, _ := repos.GetByID(ctx, web.ID)
	if got.Access != entity.RepositoryAccessActive {
		t.Fatalf("new repositories start active, got %q", got.Access)
	}

	byInstallation, err := repos.ListByInstallation(ctx, 20)
	if err != nil || len(byInstallation) != 2 {
		t.Fatalf("ListByInstallation(20) = %+v, %v", byInstallation, err)
	}

	web.ApplyAccess(entity.RepositoryAccessRemoved, 0)
	if err := repos.SaveAccess(ctx, web); err != nil {
		t.Fatalf("SaveAccess() error: %v", err)
	}
	got, _ = repos.GetByGitHubRepoID(ctx, 900)
	if got.Access != entity.RepositoryAccessRemoved || got.InstallationID != 20 {
		t.Fatalf("expected removed under installation 20, got %+v", got)
	}

	web.ApplyAccess(entity.RepositoryAccessActive, 30)
	_ = repos.SaveAccess(ctx, web)
	if moved, _ := repos.ListByInstallation(ctx, 30); len(moved) != 1 || moved[0].Access != entity.RepositoryAccessActive {
		t.Fatalf("expected acme/web active under installation 30, got %+v", moved)
	}

	// Importing again (Upsert) restores access.
	api.ApplyAccess(entity.RepositoryAccessSuspended, 0)
	_ = repos.SaveAccess(ctx, api)
	api.Access = ""
	_ = repos.Upsert(ctx, api)
	if got, _ := repos.GetByID(ctx, api.ID); got.Access != entity.RepositoryAccessActive {
		t.Fatalf("re-import must restore access, got %q", got.Access)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repos.ListByInstallation(canceled, 20); err == nil {
		t.Error("ListByInstallation: expected cancellation error")
	}
	if err := repos.SaveAccess(canceled, web); err == nil {
		t.Error("SaveAccess: expected cancellation error")
	}
}

func TestRepositoryRepository_IsFollowing(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	users := persistence.NewUserRepository(db, testCipher(t))
	repos := persistence.NewRepositoryRepository(db)

	alice := &entity.User{GitHubID: 1, Login: "alice"}
	bob := &entity.User{GitHubID: 2, Login: "bob"}
	_ = users.Upsert(ctx, alice)
	_ = users.Upsert(ctx, bob)
	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	_ = repos.SetUserFollow(ctx, alice.ID, repo.ID, true)

	if ok, err := repos.IsFollowing(ctx, alice.ID, repo.ID); err != nil || !ok {
		t.Fatalf("alice follows acme/web: got %v, %v", ok, err)
	}
	if ok, err := repos.IsFollowing(ctx, bob.ID, repo.ID); err != nil || ok {
		t.Fatalf("bob does not follow acme/web: got %v, %v", ok, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repos.IsFollowing(canceled, alice.ID, repo.ID); err == nil {
		t.Fatal("expected cancellation error")
	}
}

func TestPullRequestRepository_CheckRunsAndHeadLookup(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)

	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	open := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: 1, Number: 1, State: entity.PRStateOpen,
		MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "abc", BaseRef: "main"}
	closed := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: 2, Number: 2, State: entity.PRStateClosed,
		MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "abc", BaseRef: "main"}
	_ = prs.Upsert(ctx, open)
	_ = prs.Upsert(ctx, closed)

	if got, err := prs.ListOpenByHeadSHA(ctx, repo.ID, "abc"); err != nil || len(got) != 1 || got[0].Number != 1 {
		t.Fatalf("ListOpenByHeadSHA() = %+v, %v", got, err)
	}

	if _, err := prs.GetCheckRun(ctx, 77); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown run: expected ErrNotFound, got %v", err)
	}
	run := entity.CheckRun{ID: 77, RepositoryID: repo.ID, HeadSHA: "abc", Name: "test", Status: "in_progress"}
	if err := prs.UpsertCheckRun(ctx, run); err != nil {
		t.Fatalf("UpsertCheckRun() error: %v", err)
	}
	run.Status, run.Conclusion = "completed", "success"
	_ = prs.UpsertCheckRun(ctx, run) // same id: updated, not duplicated
	_ = prs.UpsertCheckRun(ctx, entity.CheckRun{ID: 78, RepositoryID: repo.ID, HeadSHA: "other", Status: "queued"})

	runs, err := prs.ListCheckRuns(ctx, repo.ID, "abc")
	if err != nil || len(runs) != 1 || runs[0].Status != "completed" || runs[0].Conclusion != "success" {
		t.Fatalf("ListCheckRuns() = %+v, %v", runs, err)
	}
	got, err := prs.GetCheckRun(ctx, 77)
	if err != nil || got.Name != "test" || got.Conclusion != "success" {
		t.Fatalf("GetCheckRun() = %+v, %v", got, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := prs.ListOpenByHeadSHA(canceled, repo.ID, "abc"); err == nil {
		t.Error("ListOpenByHeadSHA: expected cancellation error")
	}
	if err := prs.UpsertCheckRun(canceled, run); err == nil {
		t.Error("UpsertCheckRun: expected cancellation error")
	}
	if _, err := prs.ListCheckRuns(canceled, repo.ID, "abc"); err == nil {
		t.Error("ListCheckRuns: expected cancellation error")
	}
	if _, err := prs.GetCheckRun(canceled, 77); err == nil {
		t.Error("GetCheckRun: expected cancellation error")
	}
}

func TestRepositoryRepository_CodeownersStatusRoundTrip(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)

	repo := &entity.Repository{GitHubRepoID: 1, Owner: "a", Name: "b", FullName: "a/b", DefaultBranch: "main", CodeownersStatus: entity.CodeownersAbsent}
	_ = repos.Upsert(ctx, repo)
	got, _ := repos.GetByID(ctx, repo.ID)
	if got.CodeownersStatus != entity.CodeownersAbsent {
		t.Fatalf("expected absent, got %q", got.CodeownersStatus)
	}
	followed, _ := repos.ListByInstallation(ctx, 0)
	if len(followed) != 1 || followed[0].CodeownersStatus != entity.CodeownersAbsent {
		t.Fatalf("list must carry codeowners status: %+v", followed)
	}
}

func TestPullRequestRepository_HeadSHA(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	_ = prs.Upsert(ctx, &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: 1, Number: 7, State: entity.PRStateOpen,
		MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "sha-7", BaseRef: "main"})

	if head, ok := prs.HeadSHA(ctx, repo.ID, 7); !ok || head != "sha-7" {
		t.Fatalf("HeadSHA(7) = %q, %v", head, ok)
	}
	if _, ok := prs.HeadSHA(ctx, repo.ID, 8); ok {
		t.Fatal("unknown PR must report no head")
	}
}

func TestPullRequestRepository_ChangedFilesReplaceOnNewCommit(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	newPR := func(n int) *entity.PullRequest {
		pr := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: int64(n), Number: n, Title: "t", State: entity.PRStateOpen,
			MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "sha1", BaseRef: "main"}
		if err := prs.Upsert(ctx, pr); err != nil {
			t.Fatal(err)
		}
		return pr
	}
	one, two := newPR(1), newPR(2)

	if got, err := prs.ListChangedFiles(ctx, []uint64{one.ID, two.ID}); err != nil || len(got) != 0 {
		t.Fatalf("nothing stored yet: %+v, %v", got, err)
	}
	first := entity.PRChangedFiles{PullRequestID: one.ID, HeadSHA: "sha1", Files: []entity.ChangedFile{
		{Path: "src/a.ts", Status: "modified", Additions: 3, Deletions: 1, Patch: "@@ big patch"}, {Path: "docs/b.md", Status: "added", Additions: 9}}}
	if err := prs.SaveChangedFiles(ctx, first); err != nil {
		t.Fatalf("SaveChangedFiles() error: %v", err)
	}
	_ = prs.SaveChangedFiles(ctx, first) // idempotent: same row
	_ = prs.SaveChangedFiles(ctx, entity.PRChangedFiles{PullRequestID: two.ID, HeadSHA: "sha1"})

	got, err := prs.ListChangedFiles(ctx, []uint64{one.ID, two.ID, 999})
	if err != nil || len(got) != 2 {
		t.Fatalf("ListChangedFiles() = %+v, %v", got, err)
	}
	if f := got[one.ID]; f.HeadSHA != "sha1" || len(f.Files) != 2 || f.Files[0].Path != "src/a.ts" || f.Files[0].Additions != 3 || f.Files[1].Status != "added" {
		t.Fatalf("unexpected files: %+v", f)
	}
	if got[one.ID].Files[0].Patch != "" {
		t.Fatal("patches are not stored: ownership needs only the paths")
	}
	if f := got[two.ID]; f.HeadSHA != "sha1" || len(f.Files) != 0 {
		t.Fatalf("a PR that changes no file is still evaluated: %+v", f)
	}

	// A new commit replaces the PR's files instead of adding a second row.
	_ = prs.SaveChangedFiles(ctx, entity.PRChangedFiles{PullRequestID: one.ID, HeadSHA: "sha2", Files: []entity.ChangedFile{{Path: "src/c.ts"}}})
	got, _ = prs.ListChangedFiles(ctx, []uint64{one.ID})
	if f := got[one.ID]; f.HeadSHA != "sha2" || len(f.Files) != 1 || f.Files[0].Path != "src/c.ts" {
		t.Fatalf("expected the files of the new commit: %+v", f)
	}
	if empty, err := prs.ListChangedFiles(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("no ids: %+v, %v", empty, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := prs.SaveChangedFiles(canceled, first); err == nil {
		t.Error("SaveChangedFiles: expected cancellation error")
	}
	if _, err := prs.ListChangedFiles(canceled, []uint64{one.ID}); err == nil {
		t.Error("ListChangedFiles: expected cancellation error")
	}
}

func TestRepositoryRepository_ListFollowerIDs(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	users := persistence.NewUserRepository(db, testCipher(t))
	repos := persistence.NewRepositoryRepository(db)
	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	var ids []uint64
	for i, login := range []string{"ana", "bia", "caio"} {
		u := &entity.User{GitHubID: int64(100 + i), Login: login}
		if err := users.Upsert(ctx, u); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, u.ID)
	}
	_ = repos.SetUserFollow(ctx, ids[2], repo.ID, true)
	_ = repos.SetUserFollow(ctx, ids[0], repo.ID, true)

	got, err := repos.ListFollowerIDs(ctx, repo.ID)
	if err != nil || len(got) != 2 || got[0] != ids[0] || got[1] != ids[2] {
		t.Fatalf("ListFollowerIDs() = %v, %v (want %v and %v)", got, err, ids[0], ids[2])
	}
	if none, err := repos.ListFollowerIDs(ctx, 999); err != nil || len(none) != 0 {
		t.Fatalf("unknown repository: %v, %v", none, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repos.ListFollowerIDs(canceled, repo.ID); err == nil {
		t.Error("expected cancellation error")
	}
}

func TestPullRequestRepository_ReviewsAreUpsertedByGitHubID(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	repo := &entity.Repository{GitHubRepoID: 901, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	pr := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: 1, Number: 1, Title: "t", State: entity.PRStateOpen,
		MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "sha1", BaseRef: "main"}
	if err := prs.Upsert(ctx, pr); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	approved := entity.PullRequestReview{GitHubReviewID: 77, PullRequestID: pr.ID, ReviewerLogin: "bob", State: entity.ReviewApproved, CommitSHA: "sha1", SubmittedAt: at}

	if got, err := prs.ListReviews(ctx, []uint64{pr.ID}); err != nil || len(got) != 0 {
		t.Fatalf("nothing stored yet: %+v, %v", got, err)
	}
	changed, err := prs.UpsertReview(ctx, approved)
	if err != nil || !changed {
		t.Fatalf("first UpsertReview() = %v, %v; want changed", changed, err)
	}
	if changed, err := prs.UpsertReview(ctx, approved); err != nil || changed {
		t.Fatalf("redelivery UpsertReview() = %v, %v; want unchanged", changed, err)
	}

	dismissed := approved
	dismissed.State = entity.ReviewDismissed
	if changed, _ := prs.UpsertReview(ctx, dismissed); !changed {
		t.Fatal("a dismissal changes the review")
	}
	if changed, _ := prs.UpsertReview(ctx, approved); changed {
		t.Fatal("a late 'submitted' must not revive a dismissed review")
	}

	got, err := prs.ListReviews(ctx, []uint64{pr.ID, 999})
	if err != nil || len(got[pr.ID]) != 1 {
		t.Fatalf("ListReviews() = %+v, %v", got, err)
	}
	if r := got[pr.ID][0]; r.GitHubReviewID != 77 || r.ReviewerLogin != "bob" || r.State != entity.ReviewDismissed || r.CommitSHA != "sha1" || !r.SubmittedAt.Equal(at) {
		t.Fatalf("unexpected review: %+v", r)
	}
	if empty, err := prs.ListReviews(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("no ids: %+v, %v", empty, err)
	}

	// Filling in the reviewer type is stored but is not a change worth an event; a known type is
	// never blanked by a write that does not know it (ADR-0011).
	typed := entity.PullRequestReview{GitHubReviewID: 78, PullRequestID: pr.ID, ReviewerLogin: "copilot[bot]", State: entity.ReviewCommented, CommitSHA: "sha1", SubmittedAt: at}
	if changed, err := prs.UpsertReview(ctx, typed); err != nil || !changed {
		t.Fatalf("first typeless UpsertReview() = %v, %v; want changed", changed, err)
	}
	typed.ReviewerType = "Bot"
	if changed, err := prs.UpsertReview(ctx, typed); err != nil || changed {
		t.Fatalf("type fill UpsertReview() = %v, %v; want stored but unchanged", changed, err)
	}
	typeOf := func() string {
		t.Helper()
		all, err := prs.ListReviews(ctx, []uint64{pr.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all[pr.ID] {
			if r.GitHubReviewID == 78 {
				return r.ReviewerType
			}
		}
		t.Fatal("review 78 missing")
		return ""
	}
	if got := typeOf(); got != "Bot" {
		t.Fatalf("stored reviewer type = %q, want Bot", got)
	}
	typed.ReviewerType = ""
	if changed, err := prs.UpsertReview(ctx, typed); err != nil || changed {
		t.Fatalf("typeless redelivery UpsertReview() = %v, %v; want unchanged", changed, err)
	}
	if got := typeOf(); got != "Bot" {
		t.Fatalf("a known type was overwritten: %q", got)
	}
	typed.ReviewerType, typed.State = "", entity.ReviewDismissed
	if changed, _ := prs.UpsertReview(ctx, typed); !changed {
		t.Fatal("a state change is still a change")
	}
	if got := typeOf(); got != "Bot" {
		t.Fatalf("a state change blanked the type: %q", got)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := prs.UpsertReview(canceled, approved); err == nil {
		t.Error("UpsertReview: expected cancellation error")
	}
	if _, err := prs.ListReviews(canceled, []uint64{pr.ID}); err == nil {
		t.Error("ListReviews: expected cancellation error")
	}
}

func TestPullRequestRepository_CheckRunsKeepWhatGitHubShowsAndListManyCommitsAtOnce(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	one := &entity.Repository{GitHubRepoID: 910, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	two := &entity.Repository{GitHubRepoID: 911, Owner: "acme", Name: "api", FullName: "acme/api", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, one)
	_ = repos.Upsert(ctx, two)

	run := func(id int64, repo *entity.Repository, sha, name string) entity.CheckRun {
		return entity.CheckRun{ID: id, RepositoryID: repo.ID, HeadSHA: sha, Name: name, Status: "completed", Conclusion: "success",
			Title: "Sem mudanças em apps/" + name, DetailsURL: "https://ci.example.com/" + name}
	}
	for _, r := range []entity.CheckRun{run(1, one, "s1", "build"), run(2, one, "s1", "test"), run(3, one, "s2", "build"), run(4, two, "s1", "deploy"), run(5, one, "s9", "other")} {
		if err := prs.UpsertCheckRun(ctx, r); err != nil {
			t.Fatalf("UpsertCheckRun() error: %v", err)
		}
	}

	got, err := prs.GetCheckRun(ctx, 1)
	if err != nil || got.Title != "Sem mudanças em apps/build" || got.DetailsURL != "https://ci.example.com/build" {
		t.Fatalf("the short result and the link must round-trip: %+v, %v", got, err)
	}

	// One query for many commits: only the pairs asked for, even when a commit id repeats in another repository.
	many, err := prs.ListCheckRunsForCommits(ctx, []uint64{one.ID, two.ID}, []string{"s1", "s2"})
	if err != nil {
		t.Fatalf("ListCheckRunsForCommits() error: %v", err)
	}
	ids := map[int64]bool{}
	for _, r := range many {
		ids[r.ID] = true
	}
	if len(many) != 4 || ids[5] || !ids[1] || !ids[2] || !ids[3] || !ids[4] {
		t.Fatalf("expected runs 1-4 and not 5 (another commit): %+v", many)
	}
	if empty, err := prs.ListCheckRunsForCommits(ctx, nil, []string{"s1"}); err != nil || len(empty) != 0 {
		t.Fatalf("no repositories: %+v, %v", empty, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := prs.ListCheckRunsForCommits(canceled, []uint64{one.ID}, []string{"s1"}); err == nil {
		t.Error("expected cancellation error")
	}
}

func TestPullRequestRepository_CommitStatusesAreListedAmongTheChecks(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	repo := &entity.Repository{GitHubRepoID: 920, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)

	if _, err := prs.GetCommitStatus(ctx, 9001); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown status: expected ErrNotFound, got %v", err)
	}
	status := entity.CommitStatus{ID: 9001, RepositoryID: repo.ID, HeadSHA: "abc", Context: "Vercel", State: "pending",
		Description: "Vercel is deploying your app", TargetURL: "https://vercel.com/deploy/1"}
	if err := prs.UpsertCommitStatus(ctx, status); err != nil {
		t.Fatalf("UpsertCommitStatus() error: %v", err)
	}
	_ = prs.UpsertCommitStatus(ctx, status) // the same id again: nothing duplicated
	_ = prs.UpsertCommitStatus(ctx, entity.CommitStatus{ID: 9002, RepositoryID: repo.ID, HeadSHA: "other", Context: "Vercel", State: "success"})
	// Check runs have their own id space: a run and a status may share a number.
	_ = prs.UpsertCheckRun(ctx, entity.CheckRun{ID: 9001, RepositoryID: repo.ID, HeadSHA: "abc", Name: "Vercel Preview Comments", Status: "completed", Conclusion: "success"})

	got, err := prs.GetCommitStatus(ctx, 9001)
	if err != nil || *got != status {
		t.Fatalf("GetCommitStatus() = %+v, %v", got, err)
	}

	// Both kinds come back in one list, so CI is derived from everything GitHub shows.
	runs, err := prs.ListCheckRuns(ctx, repo.ID, "abc")
	if err != nil || len(runs) != 2 {
		t.Fatalf("ListCheckRuns() = %+v, %v", runs, err)
	}
	bySource := map[string]entity.CheckRun{}
	for _, r := range runs {
		bySource[r.Source] = r
	}
	if s := bySource[entity.CheckSourceStatus]; s.Name != "Vercel" || s.Status != "in_progress" || s.Title != "Vercel is deploying your app" || s.DetailsURL != "https://vercel.com/deploy/1" {
		t.Fatalf("the status must come back shaped like a check: %+v", s)
	}
	if c := bySource[entity.CheckSourceCheckRun]; c.Name != "Vercel Preview Comments" {
		t.Fatalf("the check run must still be there: %+v", c)
	}
	if ci := entity.DeriveCIStatus(runs); ci != entity.CIStatusPending {
		t.Fatalf("a passing check run and a pending status: CI is pending, got %q", ci)
	}

	many, err := prs.ListCheckRunsForCommits(ctx, []uint64{repo.ID}, []string{"abc", "other"})
	if err != nil || len(many) != 3 {
		t.Fatalf("ListCheckRunsForCommits() must include statuses: %+v, %v", many, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := prs.UpsertCommitStatus(canceled, status); err == nil {
		t.Error("UpsertCommitStatus: expected cancellation error")
	}
	if _, err := prs.GetCommitStatus(canceled, 9001); err == nil {
		t.Error("GetCommitStatus: expected cancellation error")
	}
}

func TestPullRequestRepository_AnalysisFailuresArePerCommitAndConverge(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	prs := persistence.NewPullRequestRepository(db)
	repo := &entity.Repository{GitHubRepoID: 900, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	_ = repos.Upsert(ctx, repo)
	pr := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: 1, Number: 7, State: entity.PRStateOpen,
		IsDependabot: true, MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "sha-1", BaseRef: "main"}
	if err := prs.Upsert(ctx, pr); err != nil {
		t.Fatal(err)
	}

	if _, err := prs.GetAnalysisFailure(ctx, pr.ID, "sha-1"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("no failure yet: %v, want ErrNotFound", err)
	}
	first := time.Date(2026, 11, 16, 20, 0, 0, 0, time.UTC)
	failure := entity.AnalysisFailure{PullRequestID: pr.ID, HeadSHA: "sha-1", ErrorKind: "forbidden", Message: "forbidden by github", FailedAt: first}
	for range 2 { // a retry that fails the same way converges
		if err := prs.RecordAnalysisFailure(ctx, failure); err != nil {
			t.Fatalf("RecordAnalysisFailure() error: %v", err)
		}
	}
	later := failure
	later.ErrorKind, later.Message, later.FailedAt = "timeout", "context deadline exceeded", first.Add(time.Minute)
	if err := prs.RecordAnalysisFailure(ctx, later); err != nil {
		t.Fatal(err)
	}

	got, err := prs.GetAnalysisFailure(ctx, pr.ID, "sha-1")
	if err != nil || got.ErrorKind != "timeout" || got.Message != "context deadline exceeded" || !got.FailedAt.Equal(later.FailedAt) {
		t.Fatalf("the latest failure of the commit = %+v, %v", got, err)
	}
	if _, err := prs.GetAnalysisFailure(ctx, pr.ID, "sha-2"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("a new commit has no failure: %v", err)
	}
}

// ADR-0011: a PR's GitHub version (pull_request.updated_at) only moves forward, so a webhook that
// arrives late is recognised as older; the same version again is accepted (redelivery, same second).
func TestPullRequestRepository_GitHubVersionOnlyMovesForward(t *testing.T) {
	t.Parallel()
	for name, db := range syncJobDatabases(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repos := persistence.NewRepositoryRepository(db)
			prs := persistence.NewPullRequestRepository(db)
			ghID := testUserID(t, 3)
			repo := &entity.Repository{GitHubRepoID: int64(ghID), Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
			if err := repos.Upsert(ctx, repo); err != nil {
				t.Fatal(err)
			}
			pr := &entity.PullRequest{RepositoryID: repo.ID, RepositoryName: "acme/web", GitHubPRID: int64(ghID), Number: 7, State: entity.PRStateOpen,
				MergeableState: entity.MergeableStateUnknown, CIStatus: entity.CIStatusNone, HeadSHA: "sha-7", BaseRef: "main"}
			if err := prs.Upsert(ctx, pr); err != nil {
				t.Fatal(err)
			}
			t0 := time.Date(2026, 11, 16, 20, 0, 0, 0, time.UTC)

			for _, step := range []struct {
				at   time.Time
				want bool
			}{
				{t0, true},                      // first version
				{t0.Add(2 * time.Minute), true}, // newer
				{t0.Add(time.Minute), false},    // arrived late: older than what is stored
				{t0.Add(2 * time.Minute), true}, // the same version again
				{t0.Add(-time.Hour), false},     // much older
			} {
				ok, err := prs.AdvancePullRequestVersion(ctx, pr.ID, step.at)
				if err != nil || ok != step.want {
					t.Fatalf("AdvancePullRequestVersion(%s) = %v, %v; want %v", step.at.Format(time.TimeOnly), ok, err, step.want)
				}
			}
		})
	}
}

// The CI memory is written only by RecordCIPresence, which reports whether it changed (so a
// redelivery or another replica announces nothing), and every read carries it. An Upsert of the
// repository (an import, a CODEOWNERS refresh with a copy read earlier) never erases it.
func TestRepositoryRepository_CIPresenceIsRecordedOnlyWhenItChanges(t *testing.T) {
	t.Parallel()
	db := openInMemoryTestDB(t)
	ctx := context.Background()
	repos := persistence.NewRepositoryRepository(db)
	users := persistence.NewUserRepository(db, testCipher(t))

	repo := &entity.Repository{GitHubRepoID: 1, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main"}
	if err := repos.Upsert(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if got, _ := repos.GetByID(ctx, repo.ID); got.CIPresence != entity.CIPresenceUnknown {
		t.Fatalf("a new repository has learned nothing, got %q", got.CIPresence)
	}

	if changed, err := repos.RecordCIPresence(ctx, repo.ID, entity.CIPresencePresent); err != nil || !changed {
		t.Fatalf("first record: changed=%v err=%v", changed, err)
	}
	if changed, err := repos.RecordCIPresence(ctx, repo.ID, entity.CIPresencePresent); err != nil || changed {
		t.Fatalf("recording what is known changes nothing: changed=%v err=%v", changed, err)
	}

	stale := *repo // read before the CI was learned
	stale.DefaultBranch = "trunk"
	if err := repos.Upsert(ctx, &stale); err != nil {
		t.Fatal(err)
	}
	if stale.CIPresence != entity.CIPresencePresent {
		t.Fatalf("Upsert returns the stored memory, got %q", stale.CIPresence)
	}

	user := &entity.User{GitHubID: 5, Login: "bia"}
	_ = users.Upsert(ctx, user)
	_ = repos.SetUserFollow(ctx, user.ID, repo.ID, true)
	for name, read := range map[string]func() (entity.CIPresence, error){
		"GetByID": func() (entity.CIPresence, error) {
			r, err := repos.GetByID(ctx, repo.ID)
			if err != nil {
				return "", err
			}
			return r.CIPresence, nil
		},
		"GetByGitHubRepoID": func() (entity.CIPresence, error) {
			r, err := repos.GetByGitHubRepoID(ctx, 1)
			if err != nil {
				return "", err
			}
			return r.CIPresence, nil
		},
		"ListFollowedByUser": func() (entity.CIPresence, error) {
			rs, err := repos.ListFollowedByUser(ctx, user.ID)
			if err != nil || len(rs) != 1 {
				return "", fmt.Errorf("%d repositories, %w", len(rs), err)
			}
			return rs[0].CIPresence, nil
		},
		"ListByInstallation": func() (entity.CIPresence, error) {
			rs, err := repos.ListByInstallation(ctx, 0)
			if err != nil || len(rs) != 1 {
				return "", fmt.Errorf("%d repositories, %w", len(rs), err)
			}
			return rs[0].CIPresence, nil
		},
	} {
		if got, err := read(); err != nil || got != entity.CIPresencePresent {
			t.Errorf("%s: presence = %q, err = %v (an Upsert must keep it)", name, got, err)
		}
	}

	if changed, err := repos.RecordCIPresence(ctx, repo.ID, entity.CIPresenceAbsent); err != nil || !changed {
		t.Fatalf("learning the opposite changes it: changed=%v err=%v", changed, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repos.RecordCIPresence(canceled, repo.ID, entity.CIPresencePresent); err == nil {
		t.Error("RecordCIPresence: expected cancellation error")
	}
}
