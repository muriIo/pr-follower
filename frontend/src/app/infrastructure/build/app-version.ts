/**
 * The release this panel was built from. A release build replaces PF_VERSION with the tag's version
 * (`ng build --define "PF_VERSION='0.3.0'"`, see the Dockerfile); anything else is a development build.
 */
declare const PF_VERSION: string | undefined;

export const APP_VERSION: string = typeof PF_VERSION === 'string' && PF_VERSION !== '' ? PF_VERSION : 'dev';

/**
 * How the version reads in the panel: "v0.3.0" for a release, "dev" for a development build, and any
 * other build (a commit, docs/production-setup.md §7.2) as it is.
 */
export function versionLabel(version: string): string {
  if (version === '' || version === 'dev') {
    return 'dev';
  }
  return /^\d+\.\d+\.\d+/.test(version) ? `v${version}` : version;
}
