import { DOCUMENT } from '@angular/common';
import { ChangeDetectionStrategy, Component, InjectionToken, inject } from '@angular/core';
import { TranslatePipe } from '../../../infrastructure/i18n/json-translation.gateway';

export const RELOAD_PAGE = new InjectionToken<() => void>('RELOAD_PAGE', {
  providedIn: 'root',
  factory: () => {
    const doc = inject(DOCUMENT);
    return () => doc.location.reload();
  },
});

/**
 * Stands where a part of the panel loaded on demand should be when its code could not be downloaded:
 * the network failed, or a new version was deployed and this tab's files are gone. The browser and
 * Angular both remember the failed import, so reloading the page is the way back.
 */
@Component({
  selector: 'app-load-error',
  standalone: true,
  imports: [TranslatePipe],
  templateUrl: './load-error.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class LoadErrorComponent {
  protected readonly reload = inject(RELOAD_PAGE);
}
