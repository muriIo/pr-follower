import { describe, expect, it } from 'vitest';
import { activityIconFor, isKnownActivityType } from './activity.models';

describe('activityIconFor', () => {
  it('gives each kind of activity its own icon and tone', () => {
    expect(activityIconFor('pr.merged', 'ok')).toEqual({ icon: 'merge', tone: 'merged' });
    expect(activityIconFor('pr.approved', 'ok')).toEqual({ icon: 'approve', tone: 'ok' });
    expect(activityIconFor('pr.opened', 'info')).toEqual({ icon: 'pr-open', tone: 'open' });
    expect(activityIconFor('repository.codeowners_updated', 'info')).toEqual({ icon: 'edit', tone: 'info' });
    expect(activityIconFor('pr.changes_requested', 'info')).toEqual({ icon: 'comment', tone: 'warn' });
    expect(activityIconFor('pr.reviewed', 'info')).toEqual({ icon: 'comment', tone: 'info' });
    expect(activityIconFor('pr.review_dismissed', 'info')).toEqual({ icon: 'dot', tone: 'info' });
    expect(activityIconFor('pr.reopened', 'info')).toEqual({ icon: 'pr-open', tone: 'open' });
    expect(activityIconFor('pr.closed', 'info')).toEqual({ icon: 'pr-closed', tone: 'fail' });
    expect(activityIconFor('pr.synchronize', 'info')).toEqual({ icon: 'commit', tone: 'info' });
    expect(activityIconFor('pr.edited', 'info')).toEqual({ icon: 'edit', tone: 'info' });
    expect(activityIconFor('pr.claimed', 'turn')).toEqual({ icon: 'claim', tone: 'turn' });
    expect(activityIconFor('pr.snoozed', 'info')).toEqual({ icon: 'snooze', tone: 'info' });
    expect(activityIconFor('ci.passed', 'ok')).toEqual({ icon: 'ci-pass', tone: 'ok' });
    expect(activityIconFor('ci.failed', 'fail')).toEqual({ icon: 'ci-fail', tone: 'fail' });
    expect(activityIconFor('ci.running', 'info')).toEqual({ icon: 'ci-run', tone: 'warn' });
    expect(activityIconFor('dependabot.command', 'info')).toEqual({ icon: 'comment', tone: 'info' });
    expect(activityIconFor('dependabot.analyzed', 'info')).toEqual({ icon: 'shield', tone: 'info' });
    expect(activityIconFor('repository.followed', 'info')).toEqual({ icon: 'repo-add', tone: 'info' });
    expect(activityIconFor('repository.access_lost', 'fail')).toEqual({ icon: 'lock', tone: 'fail' });
    expect(activityIconFor('repository.access_suspended', 'fail')).toEqual({ icon: 'lock', tone: 'fail' });
    expect(activityIconFor('repository.access_restored', 'ok')).toEqual({ icon: 'unlock', tone: 'ok' });
  });

  it('draws the readiness checklist events, and knows the live-only ones', () => {
    expect(activityIconFor('readiness.item_done', 'ok')).toEqual({ icon: 'approve', tone: 'ok' });
    expect(activityIconFor('readiness.item_missing', 'info')).toEqual({ icon: 'dot', tone: 'warn' });
    expect(activityIconFor('readiness.item_dismissed', 'info')).toEqual({ icon: 'snooze', tone: 'info' });
    expect(activityIconFor('readiness.item_restored', 'info')).toEqual({ icon: 'edit', tone: 'info' });
    for (const type of ['readiness.item_done', 'readiness.item_missing', 'readiness.item_dismissed', 'readiness.item_restored', 'repository.readiness_status', 'repository.readiness_updated']) {
      expect(isKnownActivityType(type)).toBe(true);
    }
  });

  it('falls back to a dot coloured by kind for unknown activity', () => {
    expect(activityIconFor(undefined, 'fail')).toEqual({ icon: 'dot', tone: 'fail' });
    expect(activityIconFor('something.new', 'info')).toEqual({ icon: 'dot', tone: 'info' });
  });
});
