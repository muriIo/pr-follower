import { ChangeDetectionStrategy, Component, input, output } from '@angular/core';
import { DrawerViewModel } from '../../../../application/stores/workspace.store';

/** The part of the drawer this component shows. */
export type ActionNotesViewModel = Pick<
  DrawerViewModel,
  'blocked' | 'blockedCls' | 'blockedText' | 'mergeNote' | 'ownNote' | 'showSkipCiWait' | 'skipCiWaitLabel' | 'skipCiWaitTip'
>;

/**
 * What stands before the approve and merge buttons: why they are blocked, the way out when the
 * block is a CI that has not started (the CI is down), and what else the user should know.
 */
@Component({
  selector: 'app-drawer-action-notes',
  standalone: true,
  templateUrl: './action-notes.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class ActionNotesComponent {
  readonly notes = input.required<ActionNotesViewModel>();
  /** The user chose to act on this PR without waiting for its CI to start. */
  readonly skipCiWait = output<void>();
}
