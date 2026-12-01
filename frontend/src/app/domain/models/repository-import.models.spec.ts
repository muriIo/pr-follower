import { describe, expect, it } from 'vitest';
import { ImportableRepository, filterImportableRepositories } from './repository-import.models';

function repo(fullName: string, followed = false): ImportableRepository {
  const [owner, name] = fullName.split('/');
  return {
    githubRepoId: fullName.length,
    installationId: 1,
    owner,
    name,
    fullName,
    defaultBranch: 'main',
    private: false,
    followed,
    repositoryId: followed ? 9 : null,
  };
}

describe('filterImportableRepositories', () => {
  const repos = [repo('acme/web'), repo('acme/API-gateway'), repo('acme/docs', true)];

  it('lists the followed repositories first, each group alphabetically and case-insensitively', () => {
    const many = [repo('acme/web'), repo('acme/zeta', true), repo('acme/API-gateway'), repo('acme/docs', true)];
    expect(filterImportableRepositories(many, '').map((r) => r.fullName)).toEqual([
      'acme/docs',
      'acme/zeta',
      'acme/API-gateway',
      'acme/web',
    ]);
  });

  it('pins the repositories it is told to, so following one does not move it under the cursor', () => {
    const many = [repo('acme/web', true), repo('acme/API-gateway'), repo('acme/docs')];
    const pinned = new Set([repo('acme/docs').githubRepoId]); // followed when the list was loaded
    expect(filterImportableRepositories(many, '', pinned).map((r) => r.fullName)).toEqual([
      'acme/docs',
      'acme/API-gateway',
      'acme/web',
    ]);
  });

  it('matches the query anywhere in the full name, ignoring case and surrounding spaces', () => {
    expect(filterImportableRepositories(repos, '  api ').map((r) => r.fullName)).toEqual(['acme/API-gateway']);
    expect(filterImportableRepositories(repos, 'ACME/').length).toBe(3);
    expect(filterImportableRepositories(repos, 'nothing')).toEqual([]);
  });
});
