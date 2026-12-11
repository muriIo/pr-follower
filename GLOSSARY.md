# PR Follower

A team-shared triage workspace for the pull requests a person reviews as a CODEOWNER and the Dependabot PRs of the repositories they follow.

## Triage

**Followed repository**:
A repository a user chose to see in their workspace. "Follow" means only this.
_Avoid_: Watched repository, subscribed repository

**Turn**:
Whose move a PR is waiting on, from one user's point of view, for the PR's current head commit.
_Avoid_: Status, queue state

**Minha Vez**:
The set of PRs whose turn is the user's: waiting on their review, or written by them and back in their hands (author's turn). A PR the user wrote is never waiting on their review.
_Avoid_: Inbox, my queue, waiting on me (in the UI)

**Author's turn**:
A PR the user wrote that is back in their hands: a reviewer requested changes or commented on its head commit after the author's last reply, its CI fails, it has conflicts, or it is approved and ready to merge. A draft never is. Shown in Minha Vez as "Sua vez como autor".
_Avoid_: My PRs, authored queue

**Involved PR**:
A PR the user acted on (approved, requested changes, commented, claimed or merged), until it is merged, closed or handed off. Snoozing does not involve.
_Avoid_: Followed PR, watched PR, subscribed PR

**Hand-off**:
One user passing a PR they are expected to review to a teammate, with an optional note.
_Avoid_: Reassign, delegate, transfer

**CI memory**:
What a repository is known for about CI, learned from its PRs: it runs CI (a PR reported a check), it runs none (a PR was merged without any), or nothing learned yet. A PR with no check yet in a repository that runs CI is waiting for its CI to start, not a PR without CI.
_Avoid_: CI config, CI setting (nothing is configured)

## Notifications

**Notification**:
A message to one user that something just became theirs to act on. It is created by a change, never by a state that merely persists, so a PR already in Minha Vez does not notify again.
_Avoid_: Alert, event, activity

**Notification kind**:
What a notification is about: its turn (a PR entered Minha Vez), the author's turn (a PR the user wrote came back to them, once per new reason), a high risk (a Dependabot analysis came out Alto Risco), an involved PR (merged or closed, approval dismissed, CI red after approval), or a hand-off. Each kind has its own look and its own on/off switch.
_Avoid_: Notification type, category

**Delivery channel**:
A way a notification reaches the user outside the API: the open panel, Web Push, or a future app. The API creates each notification once and the channels only deliver it.
_Avoid_: Provider, transport, sink

**Notification center**:
The place in the panel listing a user's notifications, read and unread, with the notification settings.
_Avoid_: Inbox, notification panel

**Activity**:
The team-wide log of everything that happened in followed repositories. Activity is not a notification: most activity notifies nobody.
_Avoid_: Notifications, feed

**Browser permission**:
Whether the browser lets this site show system notifications (`granted`, `denied`, `default`). It is the user's browser setting, which the panel can request but never override.
_Avoid_: Notifications enabled

**Paused notifications**:
The user's choice, in the panel, to stop system notifications while the browser permission stays granted. Notifications still reach the notification center.
_Avoid_: Disabled, muted, silenced
