import { DOCUMENT } from '@angular/common';
import { DestroyRef, Directive, ElementRef, computed, inject, signal } from '@angular/core';

/**
 * Tells whether its element is worth animating: it intersects the viewport and the tab is visible.
 * Consumers gate every animation on `active()`: when it is false an update jumps to its final state
 * (nothing is replayed once the element comes back) and looping pulses pause. Without
 * `IntersectionObserver` (old engines, jsdom) the element is assumed on screen, so nothing breaks.
 */
@Directive({
  selector: '[appInView]',
  standalone: true,
  exportAs: 'appInView',
})
export class InViewDirective {
  private readonly doc = inject(DOCUMENT);
  private readonly host = inject<ElementRef<Element>>(ElementRef);

  private readonly intersecting = signal(typeof IntersectionObserver === 'undefined');
  private readonly tabVisible = signal(this.doc.visibilityState !== 'hidden');

  /** True while the element is on screen and the tab is visible. */
  readonly active = computed(() => this.intersecting() && this.tabVisible());

  constructor() {
    const onVisibility = () => this.tabVisible.set(this.doc.visibilityState !== 'hidden');
    this.doc.addEventListener('visibilitychange', onVisibility);

    let observer: IntersectionObserver | null = null;
    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver((entries) => {
        const last = entries[entries.length - 1];
        if (last) this.intersecting.set(last.isIntersecting);
      });
      observer.observe(this.host.nativeElement);
    }

    inject(DestroyRef).onDestroy(() => {
      this.doc.removeEventListener('visibilitychange', onVisibility);
      observer?.disconnect();
    });
  }
}
