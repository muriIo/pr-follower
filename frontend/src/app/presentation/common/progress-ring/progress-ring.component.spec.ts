import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import { ProgressRingComponent } from './progress-ring.component';

function setup(inputs: Record<string, unknown>) {
  TestBed.configureTestingModule({ imports: [ProgressRingComponent] });
  const fixture = TestBed.createComponent(ProgressRingComponent);
  for (const [k, v] of Object.entries(inputs)) fixture.componentRef.setInput(k, v);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  return { fixture, el };
}

function fill(el: HTMLElement): SVGCircleElement {
  return el.querySelector('.pf-ring-fill') as SVGCircleElement;
}

/** The share of the ring that is filled, read back from the dash offset. */
function filled(el: HTMLElement): number {
  const c = fill(el);
  const circumference = Number(c.getAttribute('stroke-dasharray'));
  return 1 - Number(c.getAttribute('stroke-dashoffset')) / circumference;
}

describe('ProgressRingComponent', () => {
  it('fills the share done of the total and sizes the svg', () => {
    const { el } = setup({ done: 5, total: 7, state: 'progress', size: 18 });
    expect(filled(el)).toBeCloseTo(5 / 7, 3);
    const svg = el.querySelector('svg') as SVGElement;
    expect(svg.getAttribute('width')).toBe('18');
    expect(svg.getAttribute('aria-hidden')).toBe('true');
  });

  it('draws an empty ring when nothing is applicable instead of dividing by zero', () => {
    const { el } = setup({ done: 0, total: 0, state: 'progress' });
    expect(filled(el)).toBe(0);
  });

  it('shows a check and a full ring when complete', () => {
    const { el } = setup({ done: 7, total: 7, state: 'complete' });
    expect(filled(el)).toBeCloseTo(1, 5);
    expect(el.querySelector('.pf-ring-check')).toBeTruthy();
    expect(el.querySelector('.pf-ring-unknown')).toBeNull();
  });

  it('shows a grey question mark and no check when the check failed', () => {
    const { el } = setup({ done: 3, total: 7, state: 'failed' });
    expect(el.querySelector('.pf-ring-unknown')).toBeTruthy();
    expect(el.querySelector('.pf-ring-check')).toBeNull();
    expect(el.querySelector('svg')?.classList.contains('is-failed')).toBe(true);
  });

  it('pulses only while checking', () => {
    const { el, fixture } = setup({ done: 0, total: 0, state: 'checking' });
    const svg = el.querySelector('svg') as SVGElement;
    expect(svg.classList.contains('is-checking')).toBe(true);
    fixture.componentRef.setInput('state', 'progress');
    fixture.detectChanges();
    expect(svg.classList.contains('is-checking')).toBe(false);
  });

  it('animates the fill and runs the pulse only when animate is true', () => {
    const { el, fixture } = setup({ done: 1, total: 4, state: 'checking' });
    const svg = el.querySelector('svg') as SVGElement;
    expect(svg.classList.contains('is-animated')).toBe(false);
    fixture.componentRef.setInput('animate', true);
    fixture.detectChanges();
    expect(svg.classList.contains('is-animated')).toBe(true);
  });
});
