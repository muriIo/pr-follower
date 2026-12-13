package triage_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/triage"
)

type fakeReadinessPorts struct {
	ensured      [][]uint64
	summarised   [][]uint64
	order        []string
	ensureErr    error
	summariesErr error
	summaries    map[uint64]entity.ReadinessSummary
}

func (f *fakeReadinessPorts) RequestReadinessCheck(context.Context, uint64, string) error { return nil }

func (f *fakeReadinessPorts) EnsureReadinessChecks(_ context.Context, ids []uint64) error {
	f.ensured = append(f.ensured, ids)
	f.order = append(f.order, "ensure")
	return f.ensureErr
}

func (f *fakeReadinessPorts) ReadinessSummaries(_ context.Context, ids []uint64) (map[uint64]entity.ReadinessSummary, error) {
	f.summarised = append(f.summarised, ids)
	f.order = append(f.order, "summaries")
	return f.summaries, f.summariesErr
}

func readinessUseCase(ports *fakeReadinessPorts, wired bool) *triage.UseCase {
	userRepo := &fakeUserRepo{user: &entity.User{ID: 1, Login: "murilo"}}
	repoRepo := &fakeRepoRepo{repos: []entity.Repository{
		{ID: 10, Owner: "arvore", Name: "hive-web", FullName: "arvore/hive-web"},
		{ID: 11, Owner: "arvore", Name: "hive-api", FullName: "arvore/hive-api"},
	}}
	prRepo := &fakePRRepo{states: map[uint64]entity.UserPRState{}}
	files := &fakeFiles{byPR: map[uint64]entity.PRChangedFiles{}}
	var opts []triage.Option
	if wired {
		opts = append(opts, triage.WithReadiness(ports, ports))
	}
	return triage.NewUseCase(userRepo, repoRepo, prRepo, &fakePublisher{}, files, &fakeSyncer{store: files}, nil, opts...)
}

func TestGetWorkspaceSnapshot_CarriesEachSeatsReadinessAfterEnsuringTheChecks(t *testing.T) {
	t.Parallel()
	ports := &fakeReadinessPorts{summaries: map[uint64]entity.ReadinessSummary{
		10: {Done: 5, Applicable: 7, Unknown: 1, Status: entity.ReadinessCheckDone},
	}}
	snapshot, err := readinessUseCase(ports, true).GetWorkspaceSnapshot(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint64{10, 11}
	if !reflect.DeepEqual(ports.ensured, [][]uint64{want}) || !reflect.DeepEqual(ports.summarised, [][]uint64{want}) {
		t.Fatalf("one batched call each for the followed repositories: ensured=%v summarised=%v", ports.ensured, ports.summarised)
	}
	if !reflect.DeepEqual(ports.order, []string{"ensure", "summaries"}) {
		t.Fatalf("ensure comes first so a first load shows the pending status: %v", ports.order)
	}
	bySeat := map[uint64]*entity.ReadinessSummary{}
	for _, seat := range snapshot.Seats {
		bySeat[seat.Repository.ID] = seat.Readiness
	}
	if got := bySeat[10]; got == nil || got.Done != 5 || got.Applicable != 7 || got.Status != entity.ReadinessCheckDone {
		t.Fatalf("seat 10: %+v", got)
	}
	if bySeat[11] != nil {
		t.Fatalf("a repository never checked has no readiness: %+v", bySeat[11])
	}
	withRing, _ := json.Marshal(snapshot.Seats[0])
	withoutRing, _ := json.Marshal(snapshot.Seats[1])
	if !strings.Contains(string(withRing), `"readiness":{"done":5`) || strings.Contains(string(withoutRing), `"readiness"`) {
		t.Fatalf("readiness is serialised when present and omitted otherwise: %s / %s", withRing, withoutRing)
	}
}

func TestGetWorkspaceSnapshot_ReadinessFailuresNeverFailTheLoad(t *testing.T) {
	t.Parallel()
	for name, ports := range map[string]*fakeReadinessPorts{
		"ensuring fails":    {ensureErr: errors.New("queue down")},
		"summaries fail":    {summariesErr: errors.New("db down")},
		"both fail at once": {ensureErr: errors.New("queue down"), summariesErr: errors.New("db down")},
	} {
		snapshot, err := readinessUseCase(ports, true).GetWorkspaceSnapshot(context.Background(), 1)
		if err != nil {
			t.Fatalf("%s: the workspace loads without readiness: %v", name, err)
		}
		if len(snapshot.Seats) != 2 || snapshot.Seats[0].Readiness != nil {
			t.Fatalf("%s: %+v", name, snapshot.Seats)
		}
	}
}

func TestGetWorkspaceSnapshot_WithoutReadinessWiredNothingIsAsked(t *testing.T) {
	t.Parallel()
	ports := &fakeReadinessPorts{}
	snapshot, err := readinessUseCase(ports, false).GetWorkspaceSnapshot(context.Background(), 1)
	if err != nil || len(ports.order) != 0 || snapshot.Seats[0].Readiness != nil {
		t.Fatalf("err=%v calls=%v seat=%+v", err, ports.order, snapshot.Seats[0].Readiness)
	}
}
