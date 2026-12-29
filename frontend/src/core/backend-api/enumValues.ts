/**
 * frontend/src/core/backend-api/enumValues.ts
 *
 * Closed string sets taken from the enums Wails generates for Go string types, so the
 * frontend keeps no list of its own that could miss a value added in Go.
 */

/** A generated enum's values as plain strings, without Go's zero value. */
export type BackendEnumValue<E extends string> = Exclude<`${E}`, ''>;

/** Returns a check that a raw string from the backend is one of the enum's values. */
export const backendEnumGuard = <E extends string>(generated: Record<string, E>) => {
  const known = new Set<string>(Object.values(generated).filter((value) => value !== ''));
  return (raw: string): raw is BackendEnumValue<E> => known.has(raw);
};
