import { BRIEF_GATEWAY } from '../../../domain/gateways/brief.gateways';
import { DeferBlockBehavior, DeferBlockState, TestBed } from '@angular/core/testing';
import { BOT_FINDINGS_GATEWAY } from '../../../domain/gateways/bot-findings.gateways';
import { describe, expect, it, vi } from 'vitest';
import {
  AUTH_GATEWAY,
  LIVE_EVENT_GATEWAY,
  PULL_REQUEST_GATEWAY,
  REPOSITORY_IMPORT_GATEWAY,
  TRANSLATION_GATEWAY,
} from '../../../domain/gateways/workspace.gateways';
import { AuthenticatedUser, buildAuthenticatedUser } from '../../../domain/models/workspace.models';
import { AuthStore } from '../../../application/stores/auth.store';
import { WorkspaceShellComponent } from './workspace-shell.component';
import { loadWorkspaceFixture, OFF_BRIEF_GATEWAY } from '../../../testing/workspace-fixtures';
import { WorkspaceStore } from '../../../application/stores/workspace.store';

function setup(session: { user: AuthenticatedUser | null }, behavior = DeferBlockBehavior.Playthrough) {
  TestBed.configureTestingModule({
    deferBlockBehavior: behavior,
    imports: [WorkspaceShellComponent],
    providers: [
      { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
      AuthStore,
      { provide: BOT_FINDINGS_GATEWAY, useValue: { fetchBotFindings: async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }) } },
      {
        provide: AUTH_GATEWAY,
        useValue: {
          fetchCurrentUser: async () => session.user,
          startSignIn: vi.fn(),
          consumeAuthError: () => null,
          logout: async () => {
            session.user = null;
          },
        },
      },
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
        provide: REPOSITORY_IMPORT_GATEWAY,
        useValue: {
          listAccounts: async () => ({ accounts: [], installUrl: '' }),
          listRepositories: async () => [],
          importRepository: async () => 1,
          unfollowRepository: async () => undefined,
          consumeSetupRedirect: () => null,
        },
      },
      {
        provide: TRANSLATION_GATEWAY,
        useValue: { loadDictionary: async () => ({}) },
      },
    ],
  });

  loadWorkspaceFixture(TestBed.inject(WorkspaceStore));
}

describe('WorkspaceShellComponent', () => {
  it('checks the session, renders login-view when signed out, the workspace when signed in, and login-view after logout', async () => {
    const session: { user: AuthenticatedUser | null } = { user: null };
    setup(session);

    const fixture = TestBed.createComponent(WorkspaceShellComponent);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    // While the session is being checked neither screen flashes
    expect(el.querySelector('.pf-auth-checking')).toBeTruthy();
    expect(el.querySelector('app-login-view')).toBeNull();

    // No session -> shows login-view
    await fixture.whenStable();
    fixture.detectChanges();
    expect(el.querySelector('app-login-view')).toBeTruthy();
    expect(el.querySelector('app-sidebar-nav')).toBeNull();

    // Back from GitHub with a session -> transitions to workspace
    session.user = buildAuthenticatedUser({ id: 7, login: 'octocat', teams: ['@acme/web'] });
    await fixture.componentInstance.authStore.restore();
    fixture.detectChanges();

    expect(el.querySelector('app-login-view')).toBeNull();
    expect(el.querySelector('app-sidebar-nav')).toBeTruthy();
    // One confirmation dialog, outside .pf-app, whose Escape handler would also close the drawer.
    expect(el.querySelectorAll('app-confirm-dialog').length).toBe(1);
    expect(el.querySelector('.pf-app app-confirm-dialog')).toBeNull();
    expect(el.querySelector('app-seats-view')).toBeTruthy();
    expect(el.querySelector('app-inspection-drawer')).toBeNull();

    // Switch to Minha Vez (inbox)
    fixture.componentInstance.store.setPerspective('inbox');
    await fixture.whenStable();
    expect(el.querySelector('app-codeowners-inbox-view')).toBeTruthy();

    // Open PR #142 in inspection drawer and verify drawer width CSS var on .pf-app
    fixture.componentInstance.store.openPr(142);
    fixture.componentInstance.store.setDrawerWidth(640, 900);
    await fixture.whenStable();
    expect(el.querySelector('app-inspection-drawer')).toBeTruthy();
    const appDiv = el.querySelector('.pf-app') as HTMLElement;
    expect(appDiv.style.getPropertyValue('--pf-dw')).toBe('640px');

    // Switch to Dependabot Radar
    fixture.componentInstance.store.setPerspective('radar');
    await fixture.whenStable();
    expect(el.querySelector('app-dependabot-radar-view')).toBeTruthy();
    expect(el.querySelector('app-codeowners-inbox-view')).toBeNull();

    // Switch to Timeline
    fixture.componentInstance.store.setPerspective('timeline');
    await fixture.whenStable();
    expect(el.querySelector('app-timeline-view')).toBeTruthy();

    // Open the repository import screen
    fixture.componentInstance.store.setPerspective('import');
    await fixture.whenStable();
    expect(el.querySelector('app-repository-import-view')).toBeTruthy();

    // Logout -> returns to login-view
    await fixture.componentInstance.authStore.logout();
    fixture.detectChanges();
    expect(el.querySelector('app-login-view')).toBeTruthy();
    expect(el.querySelector('app-sidebar-nav')).toBeNull();
  });

  it('says so, with a way to reload, when the code of the open view cannot be downloaded', async () => {
    setup({ user: buildAuthenticatedUser({ id: 7, login: 'octocat', teams: [] }) }, DeferBlockBehavior.Manual);
    const fixture = TestBed.createComponent(WorkspaceShellComponent);
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    // A background download that failed stays silent until its view is opened.
    for (const block of await fixture.getDeferBlocks()) {
      await block.render(DeferBlockState.Error);
    }
    expect(el.querySelector('app-load-error')).toBeNull();

    fixture.componentInstance.store.setPerspective('timeline');
    await fixture.whenStable();
    expect(el.querySelectorAll('.pf-canvas app-load-error').length).toBe(1);

    // The PR panel keeps its place, and Escape still closes it.
    fixture.componentInstance.store.openPr(142);
    await fixture.whenStable();
    expect(el.querySelector('aside.pf-drawer app-load-error')).toBeTruthy();
  });
});
