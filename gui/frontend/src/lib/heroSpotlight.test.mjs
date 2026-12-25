import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";

const { outputText } = ts.transpileModule(
  readFileSync(new URL("./heroSpotlight.ts", import.meta.url), "utf8"),
  { compilerOptions: { module: ts.ModuleKind.ESNext } }
);
const {
  shouldShowHero,
  splitTags,
  addedAgoLabel,
  youtubeTrailerUrl,
  primaryScore,
  audiencePercent,
  moviePitchKicker,
  showPitchKicker,
  continueProgressCaption,
  slideYearLabel,
  slideRuntimeLabel,
} = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`);

const NOW_MS = Date.UTC(2026, 5, 15, 12, 0, 0);
const NOW_SEC = Math.floor(NOW_MS / 1000);

test("shouldShowHero enables Continue, unfiltered Movies, and unfiltered TV Shows only", () => {
  assert.equal(shouldShowHero("continue-watching", false, 0), true);
  assert.equal(shouldShowHero("continue-watching", false, 2), true);
  assert.equal(shouldShowHero("continue-watching", true, 0), false);
  assert.equal(shouldShowHero("movies", false, 0), true);
  assert.equal(shouldShowHero("movies", false, 1), false);
  assert.equal(shouldShowHero("movies", true, 0), false);
  assert.equal(shouldShowHero("tv-shows", false, 0), true);
  assert.equal(shouldShowHero("tv-shows", false, 1), false);
  assert.equal(shouldShowHero("favorites-movies", false, 0), false);
  assert.equal(shouldShowHero("search", false, 0), false);
});

test("splitTags trims and deduplicates case-insensitively", () => {
  assert.deepEqual(splitTags("Sci-Fi, Drama, sci-fi, , Action "), ["Sci-Fi", "Drama", "Action"]);
  assert.deepEqual(splitTags(""), []);
  assert.deepEqual(splitTags(null), []);
});

test("youtubeTrailerUrl validates YouTube video keys", () => {
  assert.equal(youtubeTrailerUrl("vKQi3bBA1y8"), "https://www.youtube.com/watch?v=vKQi3bBA1y8");
  assert.equal(youtubeTrailerUrl("  abc_123-XYZ  "), "https://www.youtube.com/watch?v=abc_123-XYZ");
  assert.equal(youtubeTrailerUrl("short"), null);
  assert.equal(youtubeTrailerUrl("bad/key?x=1"), null);
  assert.equal(youtubeTrailerUrl(""), null);
});

test("addedAgoLabel formats relative recency", () => {
  assert.equal(addedAgoLabel(NOW_SEC - 30, NOW_MS), "Added just now");
  assert.equal(addedAgoLabel(NOW_SEC - 86400, NOW_MS), "Added yesterday");
  assert.equal(addedAgoLabel(NOW_SEC - 3 * 86400, NOW_MS), "Added 3 days ago");
  assert.equal(addedAgoLabel(0, NOW_MS), "");
});

test("moviePitchKicker picks editorial hooks from recency, acclaim, and watch state", () => {
  const recent = NOW_SEC - 2 * 86400;
  const old = NOW_SEC - 40 * 86400;
  assert.equal(
    moviePitchKicker({ addedAt: recent, viewCount: 0, progressPct: 0, inProgress: false, rating: 8.4, audienceRating: 0 }, null, NOW_MS),
    "New & Acclaimed"
  );
  assert.equal(
    moviePitchKicker({ addedAt: recent, viewCount: 0, progressPct: 0, inProgress: false, rating: 6.5, audienceRating: 0 }, null, NOW_MS),
    "Just Added"
  );
  assert.equal(
    moviePitchKicker({ addedAt: old, viewCount: 0, progressPct: 0, inProgress: false, rating: 0, audienceRating: 8.1 }, null, NOW_MS),
    "Critically Acclaimed"
  );
  assert.equal(
    moviePitchKicker({ addedAt: recent, viewCount: 1, progressPct: 0, inProgress: false, rating: 8.5, audienceRating: 0 }, null, NOW_MS),
    "Acclaimed Rewatch"
  );
  assert.equal(
    moviePitchKicker({ addedAt: old, viewCount: 0, progressPct: 45, inProgress: true, rating: 7.0, audienceRating: 0 }, null, NOW_MS),
    "Continue Watching"
  );
});

test("showPitchKicker picks editorial hooks for TV shows", () => {
  const recent = NOW_SEC - 3 * 86400;
  const old = NOW_SEC - 60 * 86400;
  assert.equal(
    showPitchKicker({ addedAt: recent, unwatchedCount: 4, rating: 8.6, audienceRating: 0 }, null, NOW_MS),
    "Fresh & Acclaimed"
  );
  assert.equal(
    showPitchKicker({ addedAt: recent, unwatchedCount: 2, rating: 7.1, audienceRating: 0 }, null, NOW_MS),
    "New Episodes Waiting"
  );
  assert.equal(
    showPitchKicker({ addedAt: old, unwatchedCount: 3, rating: 7.4, audienceRating: 0 }, { status: "Returning Series" }, NOW_MS),
    "Returning Series"
  );
  assert.equal(
    showPitchKicker({ addedAt: old, unwatchedCount: 0, rating: 7.2, audienceRating: 0 }, null, NOW_MS),
    "Featured Series"
  );
});

test("primaryScore and audiencePercent avoid duplicate ratings", () => {
  assert.equal(primaryScore({ rating: 7.5, audienceRating: 8.9 }, { rating: 8.2 }), 8.2);
  assert.equal(audiencePercent({ rating: 7.5, audienceRating: 8.9 }, { rating: 8.2 }), 89);
  assert.equal(audiencePercent({ rating: 0, audienceRating: 8.9 }, null), null);
});

test("continueProgressCaption and slide metadata labels format cleanly", () => {
  assert.equal(
    continueProgressCaption({
      type: "episode",
      season: 2,
      episode: 4,
      inProgress: true,
      duration: 3600000,
      viewOffset: 1800000,
      progressPct: 50,
    }),
    "S02E04 · 30 min left"
  );
  assert.equal(
    continueProgressCaption({
      type: "episode",
      season: 1,
      episode: 2,
      inProgress: false,
      duration: 3600000,
      viewOffset: 0,
      progressPct: 0,
    }),
    "S01E02 · Up next"
  );
  assert.equal(slideYearLabel({ year: 2008 }, { year: 2008, endYear: 2013 }), "2008–2013");
  assert.equal(
    slideRuntimeLabel("tv-shows", { type: "show", seasonCount: 3, episodeCount: 24, unwatchedCount: 5, duration: 0 }),
    "3 seasons · 5 unwatched"
  );
  assert.equal(
    slideRuntimeLabel("movies", { type: "movie", seasonCount: 0, episodeCount: 0, unwatchedCount: 0, duration: 8160000 }),
    "2h 16m"
  );
});
