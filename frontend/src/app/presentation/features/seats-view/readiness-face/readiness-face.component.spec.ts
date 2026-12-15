import { BRIEF_GATEWAY } from '../../../../domain/gateways/brief.gateways';
import { OFF_BRIEF_GATEWAY } from '../../../../testing/workspace-fixtures';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ReadinessStore } from '../../../../application/stores/readiness.store';
import { READINESS_GATEWAY, ReadinessGateway } from '../../../../domain/gateways/readiness.gateways';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { ActionError } from '../../../../domain/models/action-error.models';
import { ReadinessItemKey, ReadinessItemView, RepositoryReadiness } from '../../../../domain/models/readiness.models';
import { ReadinessFaceComponent } from './readiness-face.component';

function item(key: ReadinessItemKey, state: ReadinessItemView['state'], extra: Partial<ReadinessItemView> = {}): ReadinessItemView {
  return { key, state, dismissal: null, ...extra };
}

function checklist(items: readonly ReadinessItemView[], overrides: Partial<RepositoryReadiness> = {}): RepositoryReadiness {
  return { repositoryId: 7, done: 0, applicable: 0, unknown: 0, status: 'done', items, ...overrides };
}

const MIXED = checklist([
  item('codeowners', 'done', { evidencePath: '.github/CODEOWNERS' }),
  item('branch_protection', 'missing', { docsUrl: 'https://docs.github.com/protection' }),
  item('ci_workflows', 'done'),
  item('agent_guidelines', 'missing', { suggestedPath: 'AGENTS.md', template: '# Agents\n& more', docsUrl: 'https://docs.github.com/agents' }),
  item('review_bot', 'unknown'),
  item('pr_template', 'not_applicable'),
  item('dependabot_config', 'missing', { dismissal: { byLogin: 'ana', at: '2026-12-13T10:00:00Z' } }),
]);

function setup(initial: RepositoryReadiness = MIXED, options: { animate?: boolean; pending?: Promise<RepositoryReadiness> } = {}) {
  const gateway = {
    fetchReadiness: vi.fn(() => options.pending ?? Promise.resolve(initial)),
    dismissItem: vi.fn(async () => initial),
    restoreItem: vi.fn(async () => initial),
    requestCheck: vi.fn(async () => ({ ...initial, status: 'pending' as const })),
  } satisfies ReadinessGateway;
  TestBed.configureTestingModule({
    imports: [ReadinessFaceComponent],
    providers: [
        { provide: BRIEF_GATEWAY, useValue: OFF_BRIEF_GATEWAY },
      { provide: READINESS_GATEWAY, useValue: gateway },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const fixture = TestBed.createComponent(ReadinessFaceComponent);
  fixture.componentRef.setInput('repoId', 7);
  fixture.componentRef.setInput('repoName', 'acme/web');
  fixture.componentRef.setInput('branch', 'main');
  fixture.componentRef.setInput('animate', options.animate ?? false);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const settle = async () => {
    await vi.advanceTimersByTimeAsync(0);
    fixture.detectChanges();
  };
  return { fixture, el, gateway, store: TestBed.inject(ReadinessStore), settle };
}

const rows = (el: HTMLElement) => Array.from(el.querySelectorAll<HTMLElement>('[data-row]'));
const rowKeys = (el: HTMLElement) => rows(el).map((row) => row.dataset['row']);
const button = (el: HTMLElement, label: string) =>
  Array.from(el.querySelectorAll<HTMLButtonElement>('button')).find((b) => b.textContent?.includes(label));

describe('ReadinessFaceComponent', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('asks the store to open its repository when it appears', async () => {
    const { gateway, settle } = setup();
    await settle();

    expect(gateway.fetchReadiness).toHaveBeenCalledWith(7, expect.anything());
  });

  it('lists missing items first in catalog order, then unknown ones, and collapses the done ones', async () => {
    const { el, settle } = setup();
    await settle();

    expect(rowKeys(el)).toEqual(['branch_protection', 'agent_guidelines', 'review_bot', 'pr_template', 'dependabot_config']);
    const toggle = button(el, '2 concluídos')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
  });

  it('expands the done items on request', async () => {
    const { el, settle, fixture } = setup();
    await settle();

    button(el, '2 concluídos')!.click();
    fixture.detectChanges();

    expect(rowKeys(el)).toContain('codeowners');
    expect(el.textContent).toContain('.github/CODEOWNERS');
    expect(button(el, '2 concluídos')!.getAttribute('aria-expanded')).toBe('true');
  });

  it('shows a row as a focusable line with its title and a one-line reason that opens on click', async () => {
    const { el, settle, fixture } = setup();
    await settle();

    const row = el.querySelector<HTMLElement>('[data-row="branch_protection"]')!;
    expect(row.getAttribute('tabindex')).toBe('0');
    expect(row.textContent).toContain('Branch padrão protegida');
    const why = row.querySelector<HTMLButtonElement>('button[aria-expanded]')!;
    expect(why.textContent).toContain('publica direto na branch padrão');
    expect(why.getAttribute('aria-expanded')).toBe('false');

    why.click();
    fixture.detectChanges();

    expect(why.getAttribute('aria-expanded')).toBe('true');
    expect(row.classList.contains('is-open')).toBe(true);
  });

  it('offers "Criar no GitHub" as a new-tab link to the prefilled new-file page', async () => {
    const { el, settle } = setup();
    await settle();

    const link = el.querySelector<HTMLAnchorElement>('[data-row="agent_guidelines"] a[data-action="create"]')!;
    expect(link.textContent).toContain('Criar no GitHub');
    expect(link.getAttribute('href')).toBe(
      'https://github.com/acme/web/new/main?filename=AGENTS.md&value=' + encodeURIComponent('# Agents\n& more'),
    );
    expect(link.getAttribute('target')).toBe('_blank');
    expect(link.getAttribute('rel')).toBe('noopener');
  });

  it('copies the starter template with the Clipboard API', async () => {
    const writeText = vi.fn(async () => undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    const { el, settle, fixture } = setup();
    await settle();

    button(el.querySelector<HTMLElement>('[data-row="agent_guidelines"]')!, 'Copiar template')!.click();
    await settle();

    expect(writeText).toHaveBeenCalledWith('# Agents\n& more');
    expect(el.textContent).toContain('Template copiado');
    fixture.destroy();
    vi.unstubAllGlobals();
  });

  it('still copies where the browser has no Clipboard API (a panel served over plain http)', async () => {
    vi.stubGlobal('navigator', {});
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, 'execCommand', { value: execCommand, configurable: true });
    const copiedText: string[] = [];
    execCommand.mockImplementation(() => {
      copiedText.push((document.activeElement as HTMLTextAreaElement | null)?.value ?? '');
      return true;
    });
    const { el, settle, fixture } = setup();
    await settle();

    el.querySelector<HTMLElement>('[data-row="agent_guidelines"] button[data-action="copy"]')!.click();
    await settle();

    expect(execCommand).toHaveBeenCalledWith('copy');
    expect(copiedText).toEqual(['# Agents\n& more']);
    expect(el.querySelector('[data-row="agent_guidelines"] [data-icon="copied"]')).not.toBeNull();
    expect(document.querySelector('textarea.pf-copy-buffer')).toBeNull();
    fixture.destroy();
    delete (document as unknown as Record<string, unknown>)['execCommand'];
    vi.unstubAllGlobals();
  });

  it('swaps the copy icon for a green check while the template is on the clipboard, then back', async () => {
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn(async () => undefined) } });
    const { el, settle, fixture } = setup();
    await settle();
    const row = () => el.querySelector<HTMLElement>('[data-row="agent_guidelines"]')!;
    const copy = () => row().querySelector<HTMLButtonElement>('button[data-action="copy"]')!;

    expect(copy().querySelector('[data-icon="copy"]')).not.toBeNull();
    expect(copy().classList.contains('is-copied')).toBe(false);

    vi.useFakeTimers();
    copy().click();
    await vi.advanceTimersByTimeAsync(0);
    fixture.detectChanges();
    expect(copy().querySelector('[data-icon="copied"]')).not.toBeNull();
    expect(copy().querySelector('[data-icon="copy"]')).toBeNull();
    expect(copy().classList.contains('is-copied')).toBe(true);
    expect(copy().textContent).toContain('Template copiado');

    await vi.advanceTimersByTimeAsync(2500);
    fixture.detectChanges();
    expect(copy().querySelector('[data-icon="copy"]')).not.toBeNull();
    expect(copy().classList.contains('is-copied')).toBe(false);
    vi.useRealTimers();
    fixture.destroy();
    vi.unstubAllGlobals();
  });

  it('links to the documentation when the item is not one file, and offers no create link', async () => {
    const { el, settle } = setup();
    await settle();

    const row = el.querySelector<HTMLElement>('[data-row="branch_protection"]')!;
    const docs = row.querySelector<HTMLAnchorElement>('a[data-action="docs"]')!;
    expect(docs.textContent).toContain('Ver documentação');
    expect(docs.getAttribute('href')).toBe('https://docs.github.com/protection');
    expect(docs.getAttribute('target')).toBe('_blank');
    expect(row.querySelector('a[data-action="create"]')).toBeNull();
    expect(button(row, 'Copiar template')).toBeUndefined();
  });

  it('dismisses an item with "Não se aplica" and offers an undo toast', async () => {
    const { el, settle, gateway, fixture } = setup();
    await settle();

    button(el.querySelector<HTMLElement>('[data-row="review_bot"]')!, 'Não se aplica')!.click();
    await settle();

    expect(gateway.dismissItem).toHaveBeenCalledWith(7, 'review_bot', expect.anything());
    const toast = el.querySelector('[data-toast]')!;
    expect(toast.textContent).toContain('Item marcado como não se aplica');
    button(toast as HTMLElement, 'Desfazer')!.click();
    await settle();
    fixture.detectChanges();

    expect(gateway.restoreItem).toHaveBeenCalledWith(7, 'review_bot', expect.anything());
  });

  it('shows who dismissed an item and restores it on request', async () => {
    const { el, settle, gateway } = setup();
    await settle();

    const row = el.querySelector<HTMLElement>('[data-row="dependabot_config"]')!;
    expect(row.textContent).toContain('dispensado por @ana');
    button(row, 'Restaurar')!.click();
    await settle();

    expect(gateway.restoreItem).toHaveBeenCalledWith(7, 'dependabot_config', expect.anything());
  });

  it('explains a failed check with the error message and re-queues it on "Verificar de novo"', async () => {
    const failed = checklist(MIXED.items, { status: 'failed', errorCode: 'forbidden' });
    const { el, settle, gateway } = setup(failed);
    await settle();

    const bar = el.querySelector<HTMLElement>('[data-check-failed]')!;
    expect(bar.textContent).toContain('o GitHub negou a leitura');
    expect(bar.textContent).not.toContain('actions.error');
    button(bar, 'Verificar de novo')!.click();
    await settle();

    expect(gateway.requestCheck).toHaveBeenCalledWith(7, expect.anything());
    expect(el.querySelector('[data-check-failed]')).toBeNull();
    expect(el.querySelector('[data-checking]')).not.toBeNull();
  });

  it('explains a failed check in its own words, never with an empty placeholder or a PR message', async () => {
    for (const [code, expected] of [
      ['rate_limited', 'limite de requisições do GitHub'],
      ['forbidden', 'GitHub App'],
      ['not_found', 'repositório'],
      ['github_unavailable', 'GitHub não respondeu'],
      ['something_new', 'Não foi possível verificar'],
    ] as const) {
      TestBed.resetTestingModule();
      const { el, settle } = setup(checklist(MIXED.items, { status: 'failed', errorCode: code }));
      await settle();
      const text = el.querySelector<HTMLElement>('[data-check-failed] .pf-notice-text')!.textContent!.trim();
      expect(text, code).toContain(expected);
      expect(text, code).not.toMatch(/\{|às \.|ação\. *$|\bPR\b/);
    }
  });

  it('keeps the items of a failed check and marks them as possibly stale', async () => {
    const { el, settle } = setup(checklist(MIXED.items, { status: 'failed', errorCode: 'forbidden' }));
    await settle();

    expect(rowKeys(el)).toContain('branch_protection');
    expect(el.querySelector('.pf-ready-list.is-stale')).not.toBeNull();
    expect(el.textContent).toContain('pode estar desatualizado');
  });

  it('says "verificando…" while the check is queued or running, and offers no second check', async () => {
    const { el, settle } = setup(checklist(MIXED.items, { status: 'checking' }));
    await settle();

    expect(el.querySelector('[data-checking]')!.textContent).toContain('Verificando…');
    expect(button(el, 'Verificar de novo')).toBeUndefined();
    expect(rowKeys(el).length).toBeGreaterThan(0);
  });

  it('shows the message of a failed action and lets the user dismiss it', async () => {
    const { el, settle, gateway, fixture } = setup();
    await settle();
    gateway.dismissItem.mockRejectedValueOnce(new ActionError('forbidden', 'Resource not accessible by integration'));

    button(el.querySelector<HTMLElement>('[data-row="review_bot"]')!, 'Não se aplica')!.click();
    await settle();

    const note = el.querySelector<HTMLElement>('app-notice-bar')!;
    expect(note.textContent).toContain('O GitHub negou a ação. Resource not accessible by integration');
    expect(el.querySelector('[data-toast]')).toBeNull();
    button(note, 'Dispensar')!.click();
    fixture.detectChanges();

    expect(el.querySelector('app-notice-bar')).toBeNull();
  });

  it('fills the time of a rate limit into the failure message', async () => {
    const { el, settle, gateway } = setup();
    await settle();
    gateway.requestCheck.mockRejectedValueOnce(new ActionError('rate_limited', '', '2026-12-13T15:30:00Z'));
    gateway.dismissItem.mockRejectedValueOnce(new ActionError('rate_limited', '', '2026-12-13T15:30:00Z'));

    button(el.querySelector<HTMLElement>('[data-row="review_bot"]')!, 'Não se aplica')!.click();
    await settle();

    expect(el.querySelector('app-notice-bar')!.textContent).toMatch(/às \d{2}:\d{2}/);
  });

  it('says it is loading until the first answer arrives', async () => {
    let answer!: (value: RepositoryReadiness) => void;
    const { el, settle, gateway, fixture } = setup(MIXED, {
      pending: new Promise<RepositoryReadiness>((resolve) => (answer = resolve)),
    });
    await settle();

    expect(el.querySelector('[data-loading]')!.textContent).toContain('Carregando a lista…');
    expect(gateway.fetchReadiness).toHaveBeenCalled();

    answer(MIXED);
    await settle();
    fixture.detectChanges();

    expect(el.querySelector('[data-loading]')).toBeNull();
  });

  it('points an unknown branch protection at the GitHub App permission, and only that row', async () => {
    const { el, settle } = setup(
      checklist([item('branch_protection', 'unknown'), item('review_bot', 'unknown')]),
    );
    await settle();

    const hint = el.querySelector('[data-row="branch_protection"] [data-hint]')!;
    expect(hint.textContent).toContain('Metadata');
    expect(el.querySelector('[data-row="review_bot"] [data-hint]')).toBeNull();
  });

  it('counts a single done item in the singular', async () => {
    const { el, settle } = setup(checklist([item('codeowners', 'done'), item('ci_workflows', 'missing')]));
    await settle();

    expect(button(el, '1 concluído')).toBeDefined();
    expect(el.textContent).not.toContain('1 concluídos');
  });

  describe('when an item becomes done', () => {
    const nowDone = (store: ReadinessStore) =>
      store.views.update((views) => ({
        ...views,
        7: { ...views[7], items: views[7].items.map((it) => (it.key === 'branch_protection' ? { ...it, state: 'done' as const } : it)) },
      }));

    it('ticks it off in place and files it under "concluídos" afterwards while the card is on screen', async () => {
      const { el, store, settle, fixture } = setup(MIXED, { animate: true });
      await settle();

      nowDone(store);
      fixture.detectChanges();
      await settle();

      const row = el.querySelector<HTMLElement>('[data-row="branch_protection"]')!;
      expect(row.classList.contains('is-ticking')).toBe(true);
      expect(row.closest('[data-attention]')).not.toBeNull();

      await vi.advanceTimersByTimeAsync(1500);
      fixture.detectChanges();

      expect(el.querySelector('[data-attention] [data-row="branch_protection"]')).toBeNull();
      expect(button(el, '3 concluídos')).toBeDefined();
    });

    it('just shows the final state when the card is not on screen', async () => {
      const { el, store, settle, fixture } = setup(MIXED, { animate: false });
      await settle();

      nowDone(store);
      fixture.detectChanges();
      await settle();

      expect(el.querySelector('.is-ticking')).toBeNull();
      expect(el.querySelector('[data-attention] [data-row="branch_protection"]')).toBeNull();
      expect(button(el, '3 concluídos')).toBeDefined();
    });
  });
});
