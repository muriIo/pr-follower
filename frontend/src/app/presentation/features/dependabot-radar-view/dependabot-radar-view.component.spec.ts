import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { ConfirmDialogStore } from '../../../application/stores/confirm-dialog.store';

import {
  LIVE_EVENT_GATEWAY,
  PULL_REQUEST_GATEWAY,
  TRANSLATION_GATEWAY,
} from '../../../domain/gateways/workspace.gateways';
import { DependabotRadarViewComponent } from './dependabot-radar-view.component';
import { loadWorkspaceFixture } from '../../../testing/workspace-fixtures';
import { WorkspaceStore } from '../../../application/stores/workspace.store';

describe('DependabotRadarViewComponent', () => {
  it('renders batch merge bar and Dependabot PRs grouped by risk tier', () => {
    TestBed.configureTestingModule({
      imports: [DependabotRadarViewComponent],
      providers: [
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

    const fixture = TestBed.createComponent(DependabotRadarViewComponent);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('app-batch-merge-bar')).toBeTruthy();
    expect(el.querySelectorAll('app-radar-pr-card').length).toBe(7);
  });

  it('asks before a batch, listing the PRs, and runs it on exactly those', async () => {
    TestBed.configureTestingModule({
      imports: [DependabotRadarViewComponent],
      providers: [
        { provide: PULL_REQUEST_GATEWAY, useValue: { fetchWorkspace: async () => null } },
        { provide: LIVE_EVENT_GATEWAY, useValue: { connect: () => () => undefined } },
        { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    const approve = vi.spyOn(store, 'runBatchApprove').mockResolvedValue(undefined);
    const ask = vi.spyOn(TestBed.inject(ConfirmDialogStore), 'ask').mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    const fixture = TestBed.createComponent(DependabotRadarViewComponent);
    fixture.detectChanges();
    const pending = store.safeBatchSummary().safePending;
    expect(pending.length).toBeGreaterThan(0);

    const button = (fixture.nativeElement as HTMLElement).querySelector('app-batch-merge-bar .pf-actions button') as HTMLButtonElement;
    button.click();
    await vi.waitFor(() => expect(ask).toHaveBeenCalledTimes(1));
    const request = ask.mock.calls[0][0];
    expect(request.tone).toBe('approve');
    expect(request.items).toEqual(pending.map((p) => `${p.repo}#${p.number} ${p.title}`));
    expect(approve).not.toHaveBeenCalled();

    button.click();
    await vi.waitFor(() => expect(approve).toHaveBeenCalledWith(pending.map((p) => p.id)));
  });
});
