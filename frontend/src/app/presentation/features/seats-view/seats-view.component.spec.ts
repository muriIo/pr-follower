import { BRIEF_GATEWAY } from '../../../domain/gateways/brief.gateways';
import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { READINESS_GATEWAY } from '../../../domain/gateways/readiness.gateways';
import {
  LIVE_EVENT_GATEWAY,
  PULL_REQUEST_GATEWAY,
  TRANSLATION_GATEWAY,
} from '../../../domain/gateways/workspace.gateways';
import { SeatsViewComponent } from './seats-view.component';
import { loadWorkspaceFixture, OFF_BRIEF_GATEWAY } from '../../../testing/workspace-fixtures';
import { pressAndHold, quickPress } from '../../../testing/press-and-hold';
import { WorkspaceStore } from '../../../application/stores/workspace.store';

describe('SeatsViewComponent', () => {
  it('renders seat filter pills, seat cards, and filters by turn', () => {
    TestBed.configureTestingModule({
      imports: [SeatsViewComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        {
          provide: PULL_REQUEST_GATEWAY,
          useValue: {
            fetchWorkspace: async () => null,
            approvePullRequest: async () => undefined,
            mergePullRequest: async () => ({ sha: 'a1b2c3d' }),
            commentOnPullRequest: async () => undefined,
            snoozePullRequest: async () => undefined,
            cancelServerOperation: async () => undefined,
          },
        },
        {
          provide: LIVE_EVENT_GATEWAY,
          useValue: {
            connect: (_onEvent: unknown, onState: (s: 'conectado') => void) => {
              onState('conectado');
              return () => undefined;
            },
          },
        },
        {
          provide: TRANSLATION_GATEWAY,
          useValue: { loadDictionary: async () => ({}) },
        },
      ],
    });

    loadWorkspaceFixture(TestBed.inject(WorkspaceStore));

    const fixture = TestBed.createComponent(SeatsViewComponent);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('app-seat-card').length).toBe(4);

    const filterBtns = el.querySelectorAll('.pf-filter') as NodeListOf<HTMLButtonElement>;
    expect(filterBtns.length).toBe(3);
    filterBtns[1].click();
    fixture.detectChanges();
    expect(el.querySelectorAll('app-seat-card').length).toBe(2);

    // Syncing every repository is expensive: it takes a hold.
    const runSync = vi.spyOn(fixture.componentInstance.store, 'runSync').mockResolvedValue(undefined);
    const sync = el.querySelector('app-page-header app-cancellable-action button') as HTMLButtonElement;
    quickPress(sync);
    expect(runSync).not.toHaveBeenCalled();
    pressAndHold(sync);
    expect(runSync).toHaveBeenCalledTimes(1);

    // "+ Importar repositório" opens the Vercel-style import screen
    (el.querySelector('#pf-import-open') as HTMLButtonElement).click();
    expect(fixture.componentInstance.store.view()).toBe('import');
  });
});

describe('SeatsViewComponent readiness face', () => {
  it('builds the checklist only when its card first flips, inside the back face', async () => {
    const fetchReadiness = vi.fn(async (repositoryId: number) => ({
      repositoryId, status: 'done' as const, done: 1, applicable: 2, unknown: 0, items: [],
    }));
    TestBed.configureTestingModule({
      imports: [SeatsViewComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        { provide: PULL_REQUEST_GATEWAY, useValue: { fetchWorkspace: async () => null, cancelServerOperation: async () => undefined } },
        { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
        { provide: READINESS_GATEWAY, useValue: { fetchReadiness, dismissItem: vi.fn(), restoreItem: vi.fn(), requestCheck: vi.fn() } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    store.repos.set([
      { id: 7, name: 'acme/web', branch: 'trunk', readiness: { done: 1, applicable: 2, unknown: 0, status: 'done' } },
      { id: 8, name: 'acme/api', branch: 'main', readiness: { done: 2, applicable: 2, unknown: 0, status: 'done' } },
    ]);
    const fixture = TestBed.createComponent(SeatsViewComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    expect(el.querySelector('app-readiness-face')).toBeNull();
    expect(fetchReadiness).not.toHaveBeenCalled();

    el.querySelector<HTMLButtonElement>('app-seat-card .pf-seat-gear')!.click();
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();

    const face = el.querySelector('app-seat-card .pf-seat-back-body app-readiness-face');
    expect(face).not.toBeNull();
    expect(el.querySelectorAll('app-readiness-face').length).toBe(1);
    expect(fetchReadiness).toHaveBeenCalledTimes(1);
    expect(fetchReadiness).toHaveBeenCalledWith(7, expect.anything());
  });
});
