import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { TRANSLATION_GATEWAY } from '../../../domain/gateways/workspace.gateways';
import { LoadErrorComponent, RELOAD_PAGE } from './load-error.component';

describe('LoadErrorComponent', () => {
  it('announces that this part of the panel did not load and reloads the page on request', () => {
    const reload = vi.fn();
    TestBed.configureTestingModule({
      imports: [LoadErrorComponent],
      providers: [
        { provide: TRANSLATION_GATEWAY, useValue: { loadDictionary: async () => ({}) } },
        { provide: RELOAD_PAGE, useValue: reload },
      ],
    });
    const fixture = TestBed.createComponent(LoadErrorComponent);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Não foi possível carregar esta parte do painel');
    expect(reload).not.toHaveBeenCalled();

    (el.querySelector('button') as HTMLButtonElement).click();
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
