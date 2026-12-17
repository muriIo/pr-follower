import { ChangeDetectionStrategy, Component, input, output } from '@angular/core';
import { ActionViewModel } from '../../../../application/use-cases/action-cancellation.manager';
import { TranslatePipe } from '../../../../infrastructure/i18n/json-translation.gateway';
import { HoldConfirmDirective } from '../../../common/hold-confirm/hold-confirm.directive';

export interface SafeBatchSummaryViewModel {
  readonly has: boolean;
  readonly title: string;
  readonly canApprove: boolean;
  readonly approveLabel: string;
  readonly mergeDis: string;
  readonly mergeCls: string;
  readonly mergeLabel: string;
  /** Why merging waits (GitHub is still counting an approval made here), or ''. */
  readonly mergeTip: string;
}

@Component({
  selector: 'app-batch-merge-bar',
  standalone: true,
  imports: [TranslatePipe, HoldConfirmDirective],
  templateUrl: './batch-merge-bar.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class BatchMergeBarComponent {
  readonly summary = input.required<SafeBatchSummaryViewModel>();
  readonly batchAction = input.required<ActionViewModel>();
  readonly batchApprove = output<void>();
  readonly batchMerge = output<void>();
}
