/**
 * frontend/src/shared/utils/shortRevision.ts
 *
 * Shortens the commit id or digest a revision ends with to 8 characters, as git
 * does: Argo CD's bare commit ids and Flux's `main@sha1:<id>` and
 * `sha256:<digest>` revisions. Other revisions (tags, chart versions) are
 * returned unchanged.
 */

const TRAILING_HASH = /(^|[:@])([0-9a-f]{40}|[0-9a-f]{64})$/;

export const shortRevision = (revision: string): string =>
  revision.replace(
    TRAILING_HASH,
    (_match, prefix: string, hash: string) => prefix + hash.slice(0, 8)
  );
