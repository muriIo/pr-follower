import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import {
  LIVE_EVENT_GATEWAY,
  PULL_REQUEST_GATEWAY,
  TRANSLATION_GATEWAY,
} from '../../../domain/gateways/workspace.gateways';
import { CodeownersInboxViewComponent } from './codeowners-inbox-view.component';
import { loadWorkspaceFixture } from '../../../testing/workspace-fixtures';
import { WorkspaceStore } from '../../../application/stores/workspace.store';

describe('CodeownersInboxViewComponent', () => {
  it('renders active waiting-on-me PRs and toggles muted/gated PRs', () => {
    TestBed.configureTestingModule({
      imports: [CodeownersInboxViewComponent],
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

    const fixture = TestBed.createComponent(CodeownersInboxViewComponent);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('app-inbox-pr-card').length).toBe(5);

    const toggleBtn = el.querySelector('button.pf-toggle') as HTMLButtonElement;
    toggleBtn.click();
    fixture.detectChanges();
    expect(el.querySelectorAll('app-inbox-pr-card').length).toBe(2);
    expect(el.textContent).not.toContain('Sua vez como autor');

    const store = TestBed.inject(WorkspaceStore);
    const base = store.prs().find((p) => !p.dep && p.turn)!;
    store.prs.set([...store.prs(), { ...base, id: 900, number: 900, turn: false, authorTurn: [{ key: 'inbox.authorTurn.ci_failed' }] }]);
    fixture.detectChanges();
    const sections = [...el.querySelectorAll('h2.pf-section')].map((h) => h.textContent!.trim());
    expect(sections[1]).toBe('Sua vez como autor — 1');
    expect(el.textContent).toContain('CI falhando');
  });
});
