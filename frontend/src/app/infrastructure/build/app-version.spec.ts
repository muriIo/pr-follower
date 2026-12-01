import { describe, expect, it } from 'vitest';
import { APP_VERSION, versionLabel } from './app-version';

describe('app version', () => {
  it('names a release with a "v" and shows any other build as it is', () => {
    expect(versionLabel('0.3.0')).toBe('v0.3.0');
    expect(versionLabel('0.3.0-rc.1')).toBe('v0.3.0-rc.1');
    expect(versionLabel('dev')).toBe('dev');
    expect(versionLabel('')).toBe('dev');
    // A build of a commit (docs/production-setup.md §7.2) shows the commit as is.
    expect(versionLabel('7f8a9b1c2d3e')).toBe('7f8a9b1c2d3e');
    expect(versionLabel('7f8a9b1c2d3e-dirty1764547200')).toBe('7f8a9b1c2d3e-dirty1764547200');
  });

  it('is "dev" when the build was not given a release version', () => {
    expect(APP_VERSION).toBe('dev');
  });
});
