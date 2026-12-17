import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  SeatCardViewModel,
  SeatReadinessViewModel,
} from '../../../../application/stores/workspace.store';
import { pressAndHold, quickPress } from '../../../../testing/press-and-hold';
import { SeatCardComponent } from './seat-card.component';

describe('SeatCardComponent', () => {
  it('renders seat repository header, KPIs, and PR stream rows, and emits openRadar when Dependabot pill is clicked', () => {
    const openSpy = vi.fn();
    const quickSpy = vi.fn();
    const seatVm: SeatCardViewModel = {
      name: 'arvore/hive-web',
      branch: 'main',
      cls: '',
      ciDot: 'pf-dot pf-dot-ok',
      ciCls: 'pf-ci-stable',
      ciLabel: 'CI Estável',
      ciTip: '',
      turn: 1,
      turnCls: 'pf-turn',
      deps: 3,
      depCls: 'pf-badge-baixo',
      openLabel: '4 PRs Abertos',
      isEmpty: false,
      accessKey: null,
      stream: [
        {
          id: 9142,
          number: 142,
          title: 'feat(seats): add real-time CI status pulse',
          sel: '',
          dim: '',
          showTurn: true,
          hasOwn: true,
          ownLabel: '1 arquivo seu',
          showRisk: false,
          vCls: 'pf-badge-baixo',
          riskTip: '',
          riskLabel: 'Baixo Risco',
          isApproved: false,
          approvedTip: '',
          approvedLabel: '',
          hasQuick: true,
          act: {
            idle: true,
            running: false,
            hasNote: false,
            label: '',
            pct: 0,
            note: '',
            noteCls: 'pf-note',
            dismissible: false,
            cancel: () => undefined,
            dismiss: () => undefined,
          },
          quickTip: '',
          quickLabel: 'Aprovar',
          quickDis: 'false',
          quickTone: 'approve',
          open: openSpy,
          quick: quickSpy,
        },
      ],
    };

    TestBed.configureTestingModule({ imports: [SeatCardComponent] });
    const fixture = TestBed.createComponent(SeatCardComponent);
    fixture.componentRef.setInput('seat', seatVm);
    const radarSpy = vi.fn();
    fixture.componentInstance.openRadar.subscribe(radarSpy);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('.pf-seat-name')?.textContent).toBe('arvore/hive-web');
    expect(el.textContent).toContain('#142');

    const rowBtn = el.querySelector('.pf-srow-open') as HTMLButtonElement;
    rowBtn.click();
    expect(openSpy).toHaveBeenCalledTimes(1);

    const quickBtn = el.querySelector('.pf-srow-act button') as HTMLButtonElement;
    expect(quickBtn.getAttribute('data-hold-tone')).toBe('approve');
    quickPress(quickBtn);
    expect(quickSpy).not.toHaveBeenCalled();
    pressAndHold(quickBtn);
    expect(quickSpy).toHaveBeenCalledTimes(1);

    const depBtn = el.querySelector('.pf-kpis button.pf-badge') as HTMLButtonElement;
    depBtn.click();
    expect(radarSpy).toHaveBeenCalledTimes(1);
    expect(el.querySelector('.pf-seat-access')).toBeNull();

    // A repository the GitHub App no longer reaches is flagged with a way to fix it.
    fixture.componentRef.setInput('seat', { ...seatVm, accessKey: 'seats.access.removed' });
    const fixSpy = vi.fn();
    fixture.componentInstance.fixAccess.subscribe(fixSpy);
    fixture.detectChanges();
    expect(el.querySelector('.pf-seat-access')).toBeTruthy();
    (el.querySelector('.pf-seat-access-fix') as HTMLButtonElement).click();
    expect(fixSpy).toHaveBeenCalledTimes(1);
  });
});

/** A minimal card for the readiness behaviours; only the fields the template reads. */
function baseSeat(readiness: SeatReadinessViewModel | null): SeatCardViewModel {
  return {
    name: 'arvore/hive-web',
    branch: 'main',
    cls: '',
    ciDot: 'pf-dot pf-dot-ok',
    ciCls: 'pf-ci-stable',
    ciLabel: 'CI Estável',
    ciTip: '',
    turn: 0,
    turnCls: 'pf-turn',
    deps: 0,
    depCls: 'pf-badge-zero',
    openLabel: '0 PRs Abertos',
    isEmpty: true,
    accessKey: null,
    stream: [],
    repoId: 7,
    readiness,
  };
}

const PROGRESS: SeatReadinessViewModel = {
  state: 'progress',
  done: 5,
  applicable: 7,
  pending: 2,
  unknown: 0,
  label: '5/7 · 2 pendentes',
  ariaLabel: 'Prontidão: 5 de 7 itens, 2 pendentes',
};

class FakeObserver {
  static instances: FakeObserver[] = [];
  constructor(readonly callback: (e: { isIntersecting: boolean }[]) => void) {
    FakeObserver.instances.push(this);
  }
  observe() {}
  disconnect() {}
  emit(v: boolean) {
    this.callback([{ isIntersecting: v }]);
  }
}

describe('SeatCardComponent readiness face', () => {
  const projected = Component({
    standalone: true,
    imports: [SeatCardComponent],
    template:
      '<app-seat-card [seat]="seat"><p readinessFace id="body">checklist</p></app-seat-card>',
  })(
    class {
      seat = baseSeat(PROGRESS);
    },
  );

  function setup(readiness: SeatReadinessViewModel | null = PROGRESS) {
    TestBed.configureTestingModule({ imports: [SeatCardComponent] });
    const fixture = TestBed.createComponent(SeatCardComponent);
    fixture.componentRef.setInput('seat', baseSeat(readiness));
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const q = <T extends HTMLElement>(sel: string) => el.querySelector(sel) as T;
    return { fixture, el, q };
  }

  beforeEach(() => {
    FakeObserver.instances = [];
    vi.stubGlobal('IntersectionObserver', FakeObserver);
  });
  afterEach(() => vi.unstubAllGlobals());

  it('puts the ring and its label above the name, and a gear named after the checklist on the right', () => {
    const { el, q } = setup();
    const top = q('.pf-seat-front .pf-seat-top');
    const name = q('.pf-seat-name');
    expect(top.compareDocumentPosition(name) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(top.querySelector('app-progress-ring')).toBeTruthy();
    expect(top.textContent).toContain('5/7 · 2 pendentes');
    expect(top.querySelector('.pf-seat-ready')?.getAttribute('aria-label')).toBe(
      PROGRESS.ariaLabel,
    );
    expect(top.querySelector('.pf-seat-gear')?.getAttribute('aria-label')).toBe(
      'Prontidão do repositório',
    );
    expect(el.querySelector('.pf-seat-head .pf-seat-ci')).toBeTruthy();
  });

  it('explains on hover what the ring measures', () => {
    const { q } = setup();
    const tip = q('.pf-seat-front .pf-seat-ready').getAttribute('title') ?? '';
    expect(tip).toContain('Prontidão do repositório');
    expect(tip).toContain('revisão');
    expect(tip).toContain('Clique');
  });

  it('shows nothing that suggests a state while readiness is null, yet keeps the line for alignment', () => {
    const { q } = setup(null);
    const top = q('.pf-seat-front .pf-seat-top');
    expect(top).toBeTruthy();
    expect(top.querySelector('app-progress-ring')).toBeNull();
    expect(top.querySelector('.pf-seat-gear')).toBeNull();
    expect(top.textContent?.trim()).toBe('');
  });

  it('syncs this repository from its own button, which turns while it runs', () => {
    const { fixture, q } = setup();
    expect(q('.pf-seat-sync')).toBeNull(); // the snapshot did not say which repository it is
    const run = vi.fn();
    const cancel = vi.fn();
    const act = { idle: true, running: false, hasNote: false, label: '', pct: 0, note: '', noteCls: 'pf-note', dismissible: false, cancel, dismiss: vi.fn() };
    fixture.componentRef.setInput('seat', { ...baseSeat(PROGRESS), sync: { act, run } });
    fixture.detectChanges();
    expect(q('.pf-seat-sync').getAttribute('aria-label')).toBe('Sincronizar só este repositório com o GitHub');
    q<HTMLButtonElement>('.pf-seat-sync').click();
    expect(run).toHaveBeenCalledTimes(1);

    fixture.componentRef.setInput('seat', { ...baseSeat(PROGRESS), sync: { act: { ...act, idle: false, running: true, label: 'Sincronizando...' }, run } });
    fixture.detectChanges();
    expect(q('.pf-seat-sync').getAttribute('aria-disabled')).toBe('true');
    q<HTMLButtonElement>('.pf-seat-sync').click();
    expect(run).toHaveBeenCalledTimes(1);
    const line = q('.pf-seat-syncing');
    expect(line.textContent).toContain('Sincronizando...');
    (line.querySelector('button') as HTMLButtonElement).click();
    expect(cancel).toHaveBeenCalledTimes(1);

    fixture.componentRef.setInput('seat', { ...baseSeat(PROGRESS), sync: { act: { ...act, hasNote: true, note: 'Sincronizado agora.' }, run } });
    fixture.detectChanges();
    expect(q('.pf-seat-syncing').textContent).toContain('Sincronizado agora.');
  });

  it('flips to the readiness face from the gear and from the ring, and back from the turn-back control', () => {
    const { fixture, q } = setup();
    expect(fixture.componentInstance.flipped()).toBe(false);
    q<HTMLButtonElement>('.pf-seat-gear').click();
    fixture.detectChanges();
    expect(fixture.componentInstance.flipped()).toBe(true);
    expect(q('.pf-seat').classList.contains('is-flipped')).toBe(true);
    q<HTMLButtonElement>('.pf-seat-turnback').click();
    fixture.detectChanges();
    expect(fixture.componentInstance.flipped()).toBe(false);
    q<HTMLButtonElement>('.pf-seat-ready').click();
    fixture.detectChanges();
    expect(fixture.componentInstance.flipped()).toBe(true);
  });

  it('repeats the top line on the back with the title where the gear was, and a turn-back control', () => {
    const { q } = setup();
    const top = q('.pf-seat-back .pf-seat-top');
    expect(top.querySelector('app-progress-ring')).toBeTruthy();
    expect(top.querySelector('.pf-seat-back-title')?.textContent?.trim()).toBe(
      'Prontidão do repositório',
    );
    expect(top.querySelector('.pf-seat-turnback')?.getAttribute('aria-label')).toBe(
      'Voltar aos PRs',
    );
  });

  it('hides the face that is not showing from assistive tech and the keyboard', () => {
    const { fixture, q } = setup();
    expect(q('.pf-seat-back').hasAttribute('inert')).toBe(true);
    expect(q('.pf-seat-back').getAttribute('aria-hidden')).toBe('true');
    expect(q('.pf-seat-front').hasAttribute('inert')).toBe(false);
    q<HTMLButtonElement>('.pf-seat-gear').click();
    fixture.detectChanges();
    expect(q('.pf-seat-back').hasAttribute('inert')).toBe(false);
    expect(q('.pf-seat-back').getAttribute('aria-hidden')).toBeNull();
    expect(q('.pf-seat-front').hasAttribute('inert')).toBe(true);
    expect(q('.pf-seat-front').getAttribute('aria-hidden')).toBe('true');
  });

  it('flips back on Esc inside the readiness face', () => {
    const { fixture, q } = setup();
    q<HTMLButtonElement>('.pf-seat-gear').click();
    fixture.detectChanges();
    q('.pf-seat-back').dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
    );
    fixture.detectChanges();
    expect(fixture.componentInstance.flipped()).toBe(false);
  });

  it('does not flip forward on Esc while the PR face shows', () => {
    const { fixture, q } = setup();
    q('.pf-seat-back').dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
    );
    expect(fixture.componentInstance.flipped()).toBe(false);
  });

  it('moves focus to the heading of the face that appears', async () => {
    const { fixture, q } = setup();
    document.body.appendChild(fixture.nativeElement);
    q<HTMLButtonElement>('.pf-seat-gear').click();
    fixture.detectChanges();
    await fixture.whenStable();
    expect(document.activeElement).toBe(q('.pf-seat-back-title'));
    q<HTMLButtonElement>('.pf-seat-turnback').click();
    fixture.detectChanges();
    await fixture.whenStable();
    expect(document.activeElement).toBe(q('.pf-seat-name'));
    fixture.nativeElement.remove();
  });

  it('projects the readiness face body into the back face', () => {
    TestBed.configureTestingModule({ imports: [projected] });
    const fixture = TestBed.createComponent(projected);
    fixture.detectChanges();
    const body = (fixture.nativeElement as HTMLElement).querySelector('.pf-seat-back #body');
    expect(body?.textContent).toBe('checklist');
  });

  it('animates the ring only while the card is on screen, and reports flipped-and-visible', () => {
    const { fixture, q } = setup();
    const card = fixture.componentInstance;
    expect(card.animate()).toBe(false);
    FakeObserver.instances[0].emit(true);
    fixture.detectChanges();
    expect(q('.pf-seat-front svg').classList.contains('is-animated')).toBe(true);
    expect(q('.pf-seat-back svg').classList.contains('is-animated')).toBe(false);
    expect(card.animate()).toBe(false);
    q<HTMLButtonElement>('.pf-seat-gear').click();
    fixture.detectChanges();
    expect(card.animate()).toBe(true);
    expect(q('.pf-seat-back svg').classList.contains('is-animated')).toBe(true);
    expect(q('.pf-seat-front svg').classList.contains('is-animated')).toBe(false);
    FakeObserver.instances[0].emit(false);
    fixture.detectChanges();
    expect(card.animate()).toBe(false);
  });

  it('lifts the card above its neighbours only while a flip plays on screen', () => {
    vi.useFakeTimers();
    try {
      const { fixture, el, q } = setup();
      // Off screen: the card jumps to the other face without lifting.
      expect(q('.pf-seat').classList.contains('is-instant')).toBe(true);
      q<HTMLButtonElement>('.pf-seat-gear').click();
      fixture.detectChanges();
      expect(q('.pf-seat').classList.contains('is-flipping')).toBe(false);
      expect(el.classList.contains('is-lifted')).toBe(false);

      FakeObserver.instances[0].emit(true);
      fixture.detectChanges();
      expect(q('.pf-seat').classList.contains('is-instant')).toBe(false);
      q<HTMLButtonElement>('.pf-seat-turnback').click();
      fixture.detectChanges();
      expect(q('.pf-seat').classList.contains('is-flipping')).toBe(true);
      expect(el.classList.contains('is-lifted')).toBe(true);
      vi.advanceTimersByTime(650);
      fixture.detectChanges();
      expect(q('.pf-seat').classList.contains('is-flipping')).toBe(false);
      expect(el.classList.contains('is-lifted')).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });
});
