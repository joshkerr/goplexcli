import type { Category, HeroEnrichment, HeroSlideItem } from "./types";

export const SPOTLIGHT_LIMIT = 5;
const FRESH_WINDOW_DAYS = 14;

/** Categories that display the top-of-page Hero Showcase when not searching
 * or filtering. */
export type HeroCategory = "continue-watching" | "movies" | "tv-shows";

export function isHeroCategory(cat: string): cat is HeroCategory {
  return cat === "continue-watching" || cat === "movies" || cat === "tv-shows";
}

/** Whether the top-of-page Hero Showcase should appear for the current view. */
export function shouldShowHero(
  category: Category | "search",
  showSearch: boolean,
  activeFilters: number
): boolean {
  if (showSearch || !isHeroCategory(category)) return false;
  if (category === "continue-watching") return true;
  return activeFilters === 0;
}

/** Splits a comma-separated Plex tag field into trimmed, unique entries. */
export function splitTags(csv: string | null | undefined): string[] {
  if (!csv) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of csv.split(",")) {
    const t = raw.trim();
    if (!t) continue;
    const key = t.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(t);
  }
  return out;
}

/** Relative time text ("today", "2 days ago", "3 weeks ago") from unix seconds. */
export function relativeTimeFromUnix(sec: number, nowMs = Date.now()): string {
  if (!sec || sec <= 0) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - sec * 1000) / 1000));
  if (diffSec < 60) return "just now";
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  const days = Math.floor(hrs / 24);
  if (days === 1) return "yesterday";
  if (days < 7) return `${days} days ago`;
  const weeks = Math.floor(days / 7);
  if (weeks < 5) return weeks === 1 ? "1 week ago" : `${weeks} weeks ago`;
  const months = Math.floor(days / 30);
  if (months < 12) return months === 1 ? "1 month ago" : `${months} months ago`;
  const years = Math.floor(days / 365);
  return years === 1 ? "1 year ago" : `${years} years ago`;
}

/** "Added 2 days ago" from a unix-second timestamp; "" when missing. */
export function addedAgoLabel(sec: number, nowMs = Date.now()): string {
  const rel = relativeTimeFromUnix(sec, nowMs);
  if (!rel) return "";
  if (rel === "just now" || rel === "yesterday") return `Added ${rel}`;
  return `Added ${rel}`;
}

/** True when a unix-second timestamp falls within the last `days` days. */
export function isRecentUnix(sec: number, days = FRESH_WINDOW_DAYS, nowMs = Date.now()): boolean {
  if (!sec || sec <= 0 || days <= 0) return false;
  const ageMs = nowMs - sec * 1000;
  return ageMs >= 0 && ageMs <= days * 86_400_000;
}

/** Formats minutes into "2h 16m" or "47m". */
export function formatMinutes(mins: number): string {
  if (!mins || mins <= 0) return "";
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  if (h > 0 && m > 0) return `${h}h ${m}m`;
  if (h > 0) return `${h}h`;
  return `${m}m`;
}

/** Validates a TMDB YouTube video key and builds the watch URL; null when
 * invalid or absent. */
export function youtubeTrailerUrl(key: string | null | undefined): string | null {
  if (!key) return null;
  const trimmed = key.trim();
  if (!/^[A-Za-z0-9_-]{6,20}$/.test(trimmed)) return null;
  return `https://www.youtube.com/watch?v=${trimmed}`;
}

/** Picks the primary 0-10 score (preferring TMDB/Plex rating, else audienceRating). */
export function primaryScore(
  slide: Pick<HeroSlideItem, "rating" | "audienceRating">,
  enrich?: HeroEnrichment | null
): number {
  const r = enrich?.rating || slide.rating || enrich?.audienceRating || slide.audienceRating || 0;
  return r > 0 ? r : 0;
}

/** Audience score as a 0-100 percentage when Plex reports a distinct audienceRating. */
export function audiencePercent(
  slide: Pick<HeroSlideItem, "rating" | "audienceRating">,
  enrich?: HeroEnrichment | null
): number | null {
  const aud = enrich?.audienceRating || slide.audienceRating || 0;
  const main = enrich?.rating || slide.rating || 0;
  if (aud <= 0) return null;
  // Avoid duplicating the exact same number if audienceRating was already used as main score.
  if (main <= 0 || Math.abs(aud - main) < 0.05) return null;
  return Math.max(0, Math.min(100, Math.round(aud * 10)));
}

/** Editorial marketing kicker for a spotlight movie. */
export function moviePitchKicker(
  slide: Pick<HeroSlideItem, "addedAt" | "viewCount" | "progressPct" | "inProgress" | "rating" | "audienceRating">,
  enrich?: HeroEnrichment | null,
  nowMs = Date.now()
): string {
  const watched = !slide.inProgress && (slide.viewCount > 0 || slide.progressPct >= 95);
  const fresh = isRecentUnix(slide.addedAt, FRESH_WINDOW_DAYS, nowMs);
  const score = primaryScore(slide, enrich);
  const acclaimed = score >= 7.8;

  if (slide.inProgress) return "Continue Watching";
  if (watched) return acclaimed ? "Acclaimed Rewatch" : "Worth a Rewatch";
  if (fresh && acclaimed) return "New & Acclaimed";
  if (fresh) return "Just Added";
  if (acclaimed) return "Critically Acclaimed";
  return "Recently Added";
}

/** Editorial marketing kicker for a spotlight TV show. */
export function showPitchKicker(
  slide: Pick<HeroSlideItem, "addedAt" | "unwatchedCount" | "rating" | "audienceRating">,
  enrich?: HeroEnrichment | null,
  nowMs = Date.now()
): string {
  const fresh = isRecentUnix(slide.addedAt, FRESH_WINDOW_DAYS, nowMs);
  const score = primaryScore(slide, enrich);
  const acclaimed = score >= 8.0;
  const unwatched = slide.unwatchedCount;

  if (fresh && unwatched > 0 && acclaimed) return "Fresh & Acclaimed";
  if (fresh && unwatched > 0) return "New Episodes Waiting";
  if (enrich?.status === "Returning Series" && unwatched > 0) return "Returning Series";
  if (acclaimed) return "Critically Acclaimed";
  if (unwatched > 0) return "Recently Added";
  return "Featured Series";
}

/** Remaining playback caption for a Continue Watching item. */
export function continueProgressCaption(slide: HeroSlideItem): string {
  const epTag =
    slide.type === "episode" && slide.season > 0 && slide.episode > 0
      ? `S${String(slide.season).padStart(2, "0")}E${String(slide.episode).padStart(2, "0")} · `
      : "";
  if (slide.inProgress && slide.duration > 0) {
    const minsLeft = Math.max(1, Math.ceil((slide.duration - slide.viewOffset) / 60000));
    return `${epTag}${minsLeft} min left`;
  }
  if (slide.progressPct > 0 && slide.progressPct < 95) {
    return `${epTag}${slide.progressPct}% watched`;
  }
  return `${epTag}Up next`;
}

/** Year or year span ("2008–2013") for a slide. */
export function slideYearLabel(slide: HeroSlideItem, enrich?: HeroEnrichment | null): string {
  const start = enrich?.year || slide.year || 0;
  if (!start) return "";
  const end = enrich?.endYear || 0;
  if (end > start) return `${start}–${end}`;
  return String(start);
}

/** Runtime or seasons/unwatched spec line. */
export function slideRuntimeLabel(
  category: HeroCategory,
  slide: HeroSlideItem,
  enrich?: HeroEnrichment | null
): string {
  if (category === "tv-shows" || slide.type === "show") {
    const seasons =
      slide.seasonCount > 1
        ? `${slide.seasonCount} seasons`
        : slide.seasonCount === 1
          ? "1 season"
          : `${slide.episodeCount} eps`;
    const epPart =
      slide.unwatchedCount > 0
        ? `${slide.unwatchedCount} unwatched`
        : `${slide.episodeCount} episode${slide.episodeCount === 1 ? "" : "s"}`;
    return `${seasons} · ${epPart}`;
  }
  const mins = enrich?.runtime || (slide.duration > 0 ? Math.round(slide.duration / 60000) : 0);
  return formatMinutes(mins);
}
