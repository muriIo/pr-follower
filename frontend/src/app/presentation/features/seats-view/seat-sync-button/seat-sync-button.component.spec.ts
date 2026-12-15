import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';
import { SeatSyncButtonComponent } from './seat-sync-button.component';

describe('SeatSyncButtonComponent', () => {
  it('asks for a sync on click, and turns without asking again while one runs', () => {
    const fixture = TestBed.createComponent(SeatSyncButtonComponent);
    const sync = vi.fn();
    fixture.componentInstance.sync.subscribe(sync);
    fixture.detectChanges();
    const button = (fixture.nativeElement as HTMLElement).querySelector('button')!;
    button.click();
    expect(sync).toHaveBeenCalledTimes(1);

    fixture.componentRef.setInput('running', true);
    fixture.detectChanges();
    expect(button.classList.contains('is-running')).toBe(true);
    button.click();
    expect(sync).toHaveBeenCalledTimes(1);
  });
});
