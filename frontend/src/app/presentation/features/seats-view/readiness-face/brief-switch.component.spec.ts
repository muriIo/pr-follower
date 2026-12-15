import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { BriefStore } from '../../../../application/stores/brief.store';
import { TRANSLATION_GATEWAY } from '../../../../domain/gateways/workspace.gateways';
import { ActionError } from '../../../../domain/models/action-error.models';
import { BriefRepositorySetting } from '../../../../domain/models/brief.models';
import { BriefSwitchComponent } from './brief-switch.component';

function render(setting: BriefRepositorySetting | undefined, setEnabled = vi.fn(async () => undefined)) {
  const store = {
    settings: signal<Record<number, BriefRepositorySetting>>(setting ? { 3: setting } : {}),
    settingBusy: signal<Record<number, boolean>>({}),
    provider: signal({ state: 'ready', provider: 'anthropic', model: 'm', host: 'h', checkedAt: '', problems: [] }),
    loadSetting: vi.fn(async () => undefined),
    setEnabled,
  };
  TestBed.configureTestingModule({
    imports: [BriefSwitchComponent],
    providers: [
      { provide: BriefStore, useValue: store },
      { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
    ],
  });
  const fixture = TestBed.createComponent(BriefSwitchComponent);
  fixture.componentRef.setInput('repoId', 3);
  fixture.detectChanges();
  return { store, fixture, el: fixture.nativeElement as HTMLElement };
}

describe('BriefSwitchComponent', () => {
  it('reads the repository’s setting and shows the switch under "Ajustes"', () => {
    const { el, store } = render({ available: true, enabled: true, disabledBy: '' });
    expect(store.loadSetting).toHaveBeenCalledWith(3);
    expect(el.textContent).toContain('Ajustes');
    expect(el.textContent).toContain('Resumos por IA');
    expect(el.textContent).toContain('para Anthropic (h)');
    const box = el.querySelector<HTMLInputElement>('input[role="switch"]')!;
    expect(box.checked).toBe(true);
  });

  it('turns briefs off and says who did', async () => {
    const { el, store, fixture } = render({ available: true, enabled: true, disabledBy: '' });
    el.querySelector<HTMLInputElement>('input[role="switch"]')!.click();
    expect(store.setEnabled).toHaveBeenCalledWith(3, false);
    store.settings.set({ 3: { available: true, enabled: false, disabledBy: 'ana' } });
    fixture.detectChanges();
    await fixture.whenStable();
    expect(el.textContent).toContain('Desligado por @ana');
  });

  it('shows why a flip was refused', async () => {
    const { el, fixture } = render({ available: true, enabled: true, disabledBy: '' }, vi.fn(async () => Promise.reject(new ActionError('not_found'))));
    el.querySelector<HTMLInputElement>('input[role="switch"]')!.click();
    await fixture.whenStable();
    fixture.detectChanges();
    expect(el.querySelector('[role="alert"], .pf-notice')).not.toBeNull();
  });

  it('is hidden when no provider is configured', () => {
    const { el } = render({ available: false, enabled: true, disabledBy: '' });
    expect(el.querySelector('input')).toBeNull();
  });
});
