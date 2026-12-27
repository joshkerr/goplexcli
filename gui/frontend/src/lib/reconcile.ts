import type { MediaCard, Status } from "./types";

/** Allocation-free deep structural equality for JSON-shaped DTOs. */
export function deepEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (a === null || b === null || typeof a !== "object" || typeof b !== "object") return false;
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!deepEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (Array.isArray(b)) return false;
  const oa = a as Record<string, unknown>;
  const ob = b as Record<string, unknown>;
  const ka = Object.keys(oa);
  const kb = Object.keys(ob);
  if (ka.length !== kb.length) return false;
  for (let i = 0; i < ka.length; i++) {
    const k = ka[i];
    if (!Object.prototype.hasOwnProperty.call(ob, k) || !deepEqual(oa[k], ob[k])) return false;
  }
  return true;
}

/** State updater that preserves the previous reference when structurally equal. */
export function retainEqual<T>(next: T, equal: (a: T, b: T) => boolean = deepEqual) {
  return (prev: T) => (equal(prev, next) ? prev : next);
}

/** Structural-sharing list reconciler: reuses existing element references for
 * unchanged items (so memoized cards skip re-rendering when only 1 item in a
 * 20,000-item library changes) and returns `prev` unchanged when every item
 * matches in order. */
export function reconcileByKey<T>(
  prev: T[],
  next: T[],
  keyOf: (item: T) => string,
  equal: (a: T, b: T) => boolean,
): T[] {
  if (prev === next) return prev;
  if (prev.length === 0 && next.length === 0) return prev;
  const byKey = new Map<string, T>();
  for (let i = 0; i < prev.length; i++) {
    byKey.set(keyOf(prev[i]), prev[i]);
  }
  let allSame = prev.length === next.length;
  const out = new Array<T>(next.length);
  for (let i = 0; i < next.length; i++) {
    const item = next[i];
    const old = byKey.get(keyOf(item));
    if (old !== undefined && equal(old, item)) {
      out[i] = old;
      if (allSame && prev[i] !== old) allSame = false;
    } else {
      out[i] = item;
      allSame = false;
    }
  }
  return allSame ? prev : out;
}

export function mediaCardEqual(a: MediaCard, b: MediaCard): boolean {
  return (
    a.key === b.key &&
    a.type === b.type &&
    a.title === b.title &&
    a.year === b.year &&
    a.displayTitle === b.displayTitle &&
    a.thumbURL === b.thumbURL &&
    a.progressPct === b.progressPct &&
    a.viewCount === b.viewCount &&
    a.episodeCount === b.episodeCount &&
    a.newCount === b.newCount
  );
}

/** Reconcile a grid result set by card key, preserving references for
 * unchanged cards so PosterCard's memo skips re-rendering them on quiet
 * refreshes (syncs, favorite toggles) that only change one card. */
export function reconcileCards(prev: MediaCard[], next: MediaCard[]): MediaCard[] {
  return reconcileByKey(prev, next, (c) => c.key, mediaCardEqual);
}

export function statusEqual(a: Status | null, b: Status | null): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.configured === b.configured &&
    a.hasCache === b.hasCache &&
    a.cacheCount === b.cacheCount &&
    a.lastUpdated === b.lastUpdated &&
    a.movieCount === b.movieCount &&
    a.showCount === b.showCount &&
    a.episodeCount === b.episodeCount &&
    a.mpvAvailable === b.mpvAvailable &&
    a.rcloneAvailable === b.rcloneAvailable &&
    a.rclonecpAvailable === b.rclonecpAvailable &&
    deepEqual(a.serverNames, b.serverNames) &&
    a.hasPlex === b.hasPlex &&
    a.hasLibraries === b.hasLibraries &&
    deepEqual(a.libraryNames, b.libraryNames)
  );
}
