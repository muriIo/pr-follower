import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { InViewDirective } from './in-view.directive';

@Component({
  standalone: true,
  imports: [InViewDirective],
  template: '<div appInView #v="appInView"></div>',
})
class HostComponent {}

class FakeObserver {
  static instances: FakeObserver[] = [];
  disconnected = false;
  constructor(readonly callback: (entries: { isIntersecting: boolean }[]) => void) {
    FakeObserver.instances.push(this);
  }
  observe = vi.fn();
  disconnect = () => {
    this.disconnected = true;
  };
  emit(isIntersecting: boolean) {
    this.callback([{ isIntersecting }]);
  }
}

function setVisibility(state: 'visible' | 'hidden') {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
  document.dispatchEvent(new Event('visibilitychange'));
}

describe('InViewDirective', () => {
  beforeEach(() => {
    FakeObserver.instances = [];
    vi.stubGlobal('IntersectionObserver', FakeObserver);
    setVisibility('visible');
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    setVisibility('visible');
  });

  function create() {
    TestBed.configureTestingModule({ imports: [HostComponent] });
    const fixture = TestBed.createComponent(HostComponent);
    fixture.detectChanges();
    const directive = fixture.debugElement.children[0].injector.get(InViewDirective);
    return { fixture, directive, observer: FakeObserver.instances[0] };
  }

  it('is not active until the element intersects the viewport', () => {
    const { directive, observer } = create();
    expect(observer.observe).toHaveBeenCalledTimes(1);
    expect(directive.active()).toBe(false);
    observer.emit(true);
    expect(directive.active()).toBe(true);
    observer.emit(false);
    expect(directive.active()).toBe(false);
  });

  it('is inactive while the tab is hidden even if the element intersects', () => {
    const { directive, observer } = create();
    observer.emit(true);
    setVisibility('hidden');
    expect(directive.active()).toBe(false);
    setVisibility('visible');
    expect(directive.active()).toBe(true);
  });

  it('stops observing when destroyed', () => {
    const { fixture, observer } = create();
    fixture.destroy();
    expect(observer.disconnected).toBe(true);
  });

  it('assumes the element is on screen where IntersectionObserver is missing', () => {
    vi.stubGlobal('IntersectionObserver', undefined);
    const { directive } = create();
    expect(directive.active()).toBe(true);
  });
});
