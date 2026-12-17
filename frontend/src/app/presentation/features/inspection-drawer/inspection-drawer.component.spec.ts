import { BRIEF_GATEWAY } from '../../../domain/gateways/brief.gateways';
import { TestBed } from '@angular/core/testing';
import { BOT_FINDINGS_GATEWAY } from '../../../domain/gateways/bot-findings.gateways';
import { describe, expect, it, vi } from 'vitest';
import {
  LIVE_EVENT_GATEWAY,
  PULL_REQUEST_GATEWAY,
  TRANSLATION_GATEWAY,
} from '../../../domain/gateways/workspace.gateways';
import { WorkspaceStore } from '../../../application/stores/workspace.store';
import { pressAndHold, quickPress } from '../../../testing/press-and-hold';
import { InspectionDrawerComponent } from './inspection-drawer.component';
import { loadWorkspaceFixture, OFF_BRIEF_GATEWAY } from '../../../testing/workspace-fixtures';
// @ts-expect-error: the Angular builder reads the file as text; TypeScript has no type for it.
import globalStyles from '../../../../styles.css' with { loader: 'text' };

describe('InspectionDrawerComponent', () => {
  it('renders docked PR inspection drawer with diff viewer and closes when close button is clicked', () => {
    TestBed.configureTestingModule({
      imports: [InspectionDrawerComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        WorkspaceStore,
        { provide: BOT_FINDINGS_GATEWAY, useValue: { fetchBotFindings: async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }) } },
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

    const store = TestBed.inject(WorkspaceStore);

    loadWorkspaceFixture(store);
    store.openPr(142);

    const fixture = TestBed.createComponent(InspectionDrawerComponent);
    fixture.componentRef.setInput('drawer', store.drawer()!);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('.pf-drawer-title')?.textContent).toContain('real-time CI status pulse');
    expect(el.querySelector('app-diff-viewer')).toBeTruthy();

    const closeBtn = el.querySelector('#pf-drawer-close') as HTMLButtonElement;
    closeBtn.click();
    expect(store.selectedPrId()).toBeNull();
  });

  it('resizes the docked drawer via pointer drag, double-click reset, and keyboard arrows', () => {
    TestBed.configureTestingModule({
      imports: [InspectionDrawerComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        WorkspaceStore,
        { provide: BOT_FINDINGS_GATEWAY, useValue: { fetchBotFindings: async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }) } },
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

    const store = TestBed.inject(WorkspaceStore);

    loadWorkspaceFixture(store);
    store.resetDrawerWidth();
    store.openPr(142);

    const fixture = TestBed.createComponent(InspectionDrawerComponent);
    fixture.componentRef.setInput('drawer', store.drawer()!);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    const handle = el.querySelector('#pf-drawer-resize') as HTMLElement;
    expect(handle).toBeTruthy();

    // Pointer drag left by 120px (800 -> 680) widens right-docked drawer from 560px to 680px
    handle.dispatchEvent(new PointerEvent('pointerdown', { button: 0, clientX: 800, pointerId: 1, bubbles: true }));
    expect(store.isResizingDrawer()).toBe(true);

    handle.dispatchEvent(new PointerEvent('pointermove', { clientX: 680, pointerId: 1, bubbles: true }));
    fixture.detectChanges();
    expect(store.drawerWidth()).toBe(680);

    handle.dispatchEvent(new PointerEvent('pointerup', { clientX: 680, pointerId: 1, bubbles: true }));
    expect(store.isResizingDrawer()).toBe(false);

    // Double-click resets to 560px
    handle.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    expect(store.drawerWidth()).toBe(560);

    // Keyboard ArrowLeft (+24px), ArrowRight (-24px), Home (reset to 560px)
    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
    expect(store.drawerWidth()).toBe(584);

    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
    expect(store.drawerWidth()).toBe(560);

    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
    expect(store.drawerWidth()).toBe(560);
  });

  it('approves and merges only after a hold, each in its own colour', () => {
    TestBed.configureTestingModule({
      imports: [InspectionDrawerComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        WorkspaceStore,
        { provide: BOT_FINDINGS_GATEWAY, useValue: { fetchBotFindings: async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }) } },
        { provide: PULL_REQUEST_GATEWAY, useValue: { fetchWorkspace: async () => null } },
        { provide: LIVE_EVENT_GATEWAY, useValue: { connect: () => () => undefined } },
        { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    store.openPr(142);
    const fixture = TestBed.createComponent(InspectionDrawerComponent);
    fixture.componentRef.setInput('drawer', store.drawer()!);
    const approve = vi.spyOn(store, 'approvePr').mockResolvedValue(undefined);
    const merge = vi.spyOn(store, 'mergePr').mockResolvedValue(undefined);
    fixture.componentRef.setInput('drawer', { ...store.drawer()!, showIdle: true, showApprove: true, approveDis: 'false', mergeDis: 'false' });
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    const approveBtn = el.querySelector('.pf-drawer-foot [data-hold-tone="approve"]') as HTMLButtonElement;
    const mergeBtn = el.querySelector('.pf-drawer-foot [data-hold-tone="merge"]') as HTMLButtonElement;
    quickPress(approveBtn);
    quickPress(mergeBtn);
    expect(approve).not.toHaveBeenCalled();
    expect(merge).not.toHaveBeenCalled();

    pressAndHold(approveBtn);
    expect(approve).toHaveBeenCalledWith(store.drawer()!.id);
    expect(merge).not.toHaveBeenCalled();
    pressAndHold(mergeBtn);
    expect(merge).toHaveBeenCalledWith(store.drawer()!.id);
  });

  it('leaves no gap where a section has nothing to show', async () => {
    TestBed.configureTestingModule({
      imports: [InspectionDrawerComponent],
      providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
        WorkspaceStore,
        { provide: BOT_FINDINGS_GATEWAY, useValue: { fetchBotFindings: async () => ({ enabled: false, findings: [], threadsTotal: 0, truncated: false }) } },
        { provide: PULL_REQUEST_GATEWAY, useValue: { fetchWorkspace: async () => null } },
        { provide: LIVE_EVENT_GATEWAY, useValue: { connect: () => () => undefined } },
        { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
      ],
    });
    const store = TestBed.inject(WorkspaceStore);
    loadWorkspaceFixture(store);
    store.openPr(142);
    const fixture = TestBed.createComponent(InspectionDrawerComponent);
    fixture.componentRef.setInput('drawer', store.drawer()!);
    fixture.detectChanges();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(fixture.nativeElement.querySelector('.pf-bots')).toBeNull(); // the module answered that it is off
    });

    const style = document.createElement('style');
    style.textContent = globalStyles as string;
    document.head.append(style);
    document.body.append(fixture.nativeElement);
    try {
      // The body and the footer are flex columns with a gap: an empty host that keeps a box doubles it.
      const el = fixture.nativeElement as HTMLElement;
      const empty = [...el.querySelectorAll('.pf-drawer-body > *, .pf-drawer-foot > *')].filter((child) => child.childElementCount === 0 && !child.textContent?.trim());
      expect(empty.map((host) => host.localName)).toEqual(expect.arrayContaining(['app-pr-brief', 'app-bot-findings', 'app-cancellable-action']));
      const boxed = empty.filter((host) => getComputedStyle(host).display !== 'contents').map((host) => host.localName);
      expect(boxed).toEqual([]);
    } finally {
      style.remove();
    }
  });
});
