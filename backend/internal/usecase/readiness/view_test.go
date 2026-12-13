package readiness

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

func TestReadiness_RefusesAUserWhoDoesNotFollowTheRepository(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	seedChecked(h, 10)

	for _, userID := range []uint64{2, 1} {
		repoID := uint64(10)
		if userID == 1 {
			repoID = 99 // followed by nobody
		}
		if _, err := h.uc.Readiness(context.Background(), userID, repoID); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("user %d repo %d: expected ErrNotFound, got %v", userID, repoID, err)
		}
	}
	if h.store.count("listItems") != 0 {
		t.Fatal("nothing is read for a user who may not see the repository")
	}
}

func TestReadiness_ListsEveryCatalogItemInOrderWithItsDismissalAndTheCounts(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	seedChecked(h, 10)
	h.reviews.activity[10] = entity.ReviewActivity{AnyReview: true, BotReview: true}
	at := t0.Add(-time.Hour)
	if _, err := h.store.DismissReadinessItem(context.Background(), entity.ReadinessDismissal{
		RepositoryID: 10, ItemKey: entity.ReadinessCIWorkflows, DismissedByLogin: "bia", DismissedAt: at,
	}); err != nil {
		t.Fatal(err)
	}

	v, err := h.uc.Readiness(context.Background(), 1, 10)
	if err != nil {
		t.Fatalf("Readiness() error: %v", err)
	}
	if len(v.Items) != len(service.ReadinessCatalog) {
		t.Fatalf("expected every catalog item: %d", len(v.Items))
	}
	for i, def := range service.ReadinessCatalog {
		if v.Items[i].Key != def.Key || v.Items[i].SuggestedPath != def.SuggestedPath || v.Items[i].DocsURL != def.DocsURL || v.Items[i].Template != def.Template {
			t.Fatalf("item %d should mirror the catalog: %+v", i, v.Items[i])
		}
	}
	byKey := map[entity.ReadinessItemKey]ItemView{}
	for _, it := range v.Items {
		byKey[it.Key] = it
	}
	if got := byKey[entity.ReadinessCodeowners]; got.State != entity.ReadinessDone || got.EvidencePath != "CODEOWNERS" || got.Dismissal != nil {
		t.Fatalf("codeowners: %+v", got)
	}
	if got := byKey[entity.ReadinessReviewBot].State; got != entity.ReadinessDone {
		t.Fatalf("review_bot is evaluated fresh, got %s", got)
	}
	d := byKey[entity.ReadinessCIWorkflows].Dismissal
	if d == nil || d.ByLogin != "bia" || !d.At.Equal(at) {
		t.Fatalf("the dismissal says who and when: %+v", d)
	}
	if byKey[entity.ReadinessCIWorkflows].State != entity.ReadinessMissing {
		t.Fatal("a dismissal never changes the stored state")
	}
	if v.Status != entity.ReadinessCheckDone || v.Done != 4 || v.Applicable != 5 || v.Unknown != 1 {
		t.Fatalf("status/counts: %+v", v)
	}
}

func TestReadiness_QueuesACheckWhenProtectionWasNeverReadOrIsOld(t *testing.T) {
	t.Parallel()
	for name, protectionAt := range map[string]time.Time{
		"never": {}, "old": t0.Add(-61 * time.Minute),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(repoWeb)
			h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}
			h.gh.trees["web"] = fullTree("t")
			seedChecked(h, 10)
			h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckDone, ProtectionCheckedAt: protectionAt})

			if _, err := h.uc.Readiness(context.Background(), 1, 10); err != nil {
				t.Fatal(err)
			}
			h.uc.wait()

			if h.store.count("enqueue") != 1 {
				t.Fatalf("a stale reading queues one check, got %d", h.store.count("enqueue"))
			}
			if got := h.store.check(10).TriggerLogin; got != "" {
				t.Fatalf("opening the card credits nobody: %q", got)
			}
		})
	}
}

func TestReadiness_LeavesAFreshOrRunningCheckAlone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]entity.ReadinessCheck{
		"fresh":    {RepositoryID: 10, Status: entity.ReadinessCheckDone, ProtectionCheckedAt: t0.Add(-59 * time.Minute)},
		"pending":  {RepositoryID: 10, Status: entity.ReadinessCheckPending},
		"checking": {RepositoryID: 10, Status: entity.ReadinessCheckChecking, ClaimedAt: t0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(repoWeb)
			h.store.seedCheck(c)
			if _, err := h.uc.Readiness(context.Background(), 1, 10); err != nil {
				t.Fatal(err)
			}
			h.uc.wait()
			if h.store.count("enqueue") != 0 {
				t.Fatalf("no new check wanted, got %d enqueues", h.store.count("enqueue"))
			}
		})
	}
}

func TestReadiness_AnswersBeforeTheQueuedCheckIsRecorded(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.enqueueGate = make(chan struct{})
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckDone})
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}
	h.gh.trees["web"] = fullTree("t")

	done := make(chan entity.ReadinessCheckStatus, 1)
	go func() {
		v, err := h.uc.Readiness(context.Background(), 1, 10)
		if err != nil {
			t.Error(err)
		}
		done <- v.Status
	}()
	select {
	case status := <-done:
		if status != entity.ReadinessCheckPending {
			t.Fatalf("the answer already says a check is coming: %s", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Readiness waited for the queue")
	}
	close(h.store.enqueueGate)
	h.uc.wait()
}

func TestReadiness_ARepositoryNeverCheckedReportsPendingAndQueuesIt(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}
	h.gh.trees["web"] = fullTree("t")

	v, err := h.uc.Readiness(context.Background(), 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	h.uc.wait()
	if v.Status != entity.ReadinessCheckPending || len(v.Items) != len(service.ReadinessCatalog) {
		t.Fatalf("unexpected view: %+v", v)
	}
	if got := h.store.check(10).Status; got != entity.ReadinessCheckDone {
		t.Fatalf("the queued check should have run, got %s", got)
	}
}

func TestDismiss_StoresAnnouncesAndStaysQuietOnRepeat(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)

	if err := h.uc.Dismiss(context.Background(), 1, 10, entity.ReadinessLinterConfig); err != nil {
		t.Fatalf("Dismiss() error: %v", err)
	}
	got := h.pub.ofType(entity.EventReadinessItemDismiss)
	if len(got) != 1 || got[0].ActorLogin != "ana" || got[0].Params["item"] != "linter_config" || got[0].RepositoryName != "acme/web" || got[0].RepositoryID != 10 {
		t.Fatalf("expected one dismissal event by ana: %+v", got)
	}
	if n := len(h.pub.ofType(entity.EventReadinessUpdated)); n != 1 {
		t.Fatalf("expected one updated event, got %d", n)
	}
	d := h.store.dismissed[10][entity.ReadinessLinterConfig]
	if d.DismissedByUserID != 1 || d.DismissedByLogin != "ana" || !d.DismissedAt.Equal(t0) {
		t.Fatalf("unexpected stored dismissal: %+v", d)
	}

	if err := h.uc.Dismiss(context.Background(), 1, 10, entity.ReadinessLinterConfig); err != nil {
		t.Fatal(err)
	}
	if len(h.pub.all()) != 2 {
		t.Fatalf("a repeat changes nothing and announces nothing: %+v", h.pub.all())
	}
}

func TestDismiss_RejectsAnUnknownItemAndAnOutsider(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	if err := h.uc.Dismiss(context.Background(), 1, 10, "nope"); !errors.Is(err, entity.ErrInvalidInput) {
		t.Fatalf("unknown key: expected ErrInvalidInput, got %v", err)
	}
	if err := h.uc.Dismiss(context.Background(), 2, 10, entity.ReadinessLinterConfig); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("outsider: expected ErrNotFound, got %v", err)
	}
	if len(h.store.dismissed) != 0 || len(h.pub.all()) != 0 {
		t.Fatal("nothing stored or announced")
	}
}

func TestRestore_RemovesAnnouncesAndStaysQuietWhenThereWasNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	if err := h.uc.Dismiss(context.Background(), 1, 10, entity.ReadinessLinterConfig); err != nil {
		t.Fatal(err)
	}
	before := len(h.pub.all())

	if err := h.uc.Restore(context.Background(), 1, 10, entity.ReadinessLinterConfig); err != nil {
		t.Fatalf("Restore() error: %v", err)
	}
	got := h.pub.ofType(entity.EventReadinessItemRestored)
	if len(got) != 1 || got[0].ActorLogin != "ana" || got[0].Params["item"] != "linter_config" {
		t.Fatalf("expected one restore event by ana: %+v", got)
	}
	if len(h.pub.all()) != before+2 {
		t.Fatalf("restored + updated: %+v", h.pub.all())
	}

	after := len(h.pub.all())
	if err := h.uc.Restore(context.Background(), 1, 10, entity.ReadinessLinterConfig); err != nil {
		t.Fatal(err)
	}
	if len(h.pub.all()) != after {
		t.Fatal("restoring what is not dismissed announces nothing")
	}
	if err := h.uc.Restore(context.Background(), 1, 10, "nope"); !errors.Is(err, entity.ErrInvalidInput) {
		t.Fatalf("unknown key: %v", err)
	}
}

func TestRequestCheck_QueuesTheCheckCreditedToTheUser(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}
	h.gh.trees["web"] = fullTree("t")

	if err := h.uc.RequestCheck(context.Background(), 1, 10); err != nil {
		t.Fatalf("RequestCheck() error: %v", err)
	}
	h.uc.wait()
	if got := h.store.check(10).TriggerLogin; got != "ana" {
		t.Fatalf("the check is credited to the user: %q", got)
	}
	if err := h.uc.RequestCheck(context.Background(), 2, 10); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("outsider: expected ErrNotFound, got %v", err)
	}
}

// Like the summary, the flipped card shows an error only while the check is failed.
func TestReadiness_ShowsTheErrorCodeOnlyForAFailedCheck(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	seedChecked(h, 10)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckPending, ErrorCode: "rate_limited", ProtectionCheckedAt: t0})

	got, err := h.uc.Readiness(context.Background(), 1, 10)
	if err != nil {
		t.Fatalf("Readiness() error: %v", err)
	}
	if got.ErrorCode != "" {
		t.Fatalf("a re-queued check shows no old error, got %q", got.ErrorCode)
	}
}
