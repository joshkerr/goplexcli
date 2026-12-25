import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../lib/api";
import {
  addedAgoLabel,
  audiencePercent,
  continueProgressCaption,
  moviePitchKicker,
  primaryScore,
  relativeTimeFromUnix,
  showPitchKicker,
  slideRuntimeLabel,
  slideYearLabel,
  splitTags,
  youtubeTrailerUrl,
  type HeroCategory,
} from "../lib/heroSpotlight";
import type { HeroEnrichment, HeroSlideItem, MediaCard } from "../lib/types";
import HeroShowcase, { type HeroCredit, type HeroSlide } from "./HeroShowcase";

const RAIL_LABELS: Record<HeroCategory, string> = {
  "continue-watching": "Continue watching titles",
  movies: "Recently added movies",
  "tv-shows": "Recently updated TV shows",
};

function cardStubFor(item: HeroSlideItem): MediaCard {
  return {
    key: item.detailsKey || item.key,
    type: item.type,
    title: item.title,
    year: item.year,
    displayTitle: item.title,
    thumbURL: item.thumbURL,
    progressPct: item.progressPct,
    viewCount: item.viewCount,
    episodeCount: item.episodeCount,
    newCount: 0,
  };
}

/** Data-backed cinema showcase for Continue Watching, Movies, and TV Shows.
 * Loads featured items immediately from the local media cache, then hydrates
 * each slide asynchronously with TMDB and/or live Plex metadata (logos,
 * textless backdrops, theatrical posters, taglines, ratings, credits, trailers). */
export function LibrarySpotlight({
  category,
  paused = false,
  refreshKey = 0,
  mpvAvailable = true,
  onSelect,
  onSearch,
  onError,
  onOpenTrailer,
}: {
  category: HeroCategory;
  paused?: boolean;
  /** Increment when the library cache or settings change to reload slides. */
  refreshKey?: number;
  mpvAvailable?: boolean;
  onSelect: (card: MediaCard) => void;
  onSearch?: (query: string) => void;
  onError: (message: string) => void;
  onOpenTrailer?: (url: string) => void;
}) {
  const [items, setItems] = useState<HeroSlideItem[]>([]);
  const [enrichments, setEnrichments] = useState<Record<string, HeroEnrichment>>({});
  const [launchingKey, setLaunchingKey] = useState<string | null>(null);

  useEffect(() => {
    let stale = false;
    api
      .getHeroSlides(category)
      .then((list) => {
        if (!stale) setItems(list);
      })
      .catch(() => {
        if (!stale) setItems([]);
      });
    return () => {
      stale = true;
    };
  }, [category, refreshKey]);

  const keysSig = items.map((s) => s.key).join("\n");

  useEffect(() => {
    if (items.length === 0) return;
    let stale = false;
    for (const item of items) {
      api
        .getHeroEnrichment(item.key)
        .then((e) => {
          if (stale || !e) return;
          setEnrichments((prev) => ({ ...prev, [item.key]: e }));
        })
        .catch(() => {});
    }
    return () => {
      stale = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keysSig, refreshKey]);

  const playSlide = useCallback(
    async (item: HeroSlideItem) => {
      if (item.playKeys.length === 0) return;
      if (!mpvAvailable) {
        onError("mpv is not installed");
        return;
      }
      setLaunchingKey(item.key);
      try {
        await api.play(item.playKeys, item.playResume);
      } catch (e: any) {
        onError(String(e?.message ?? e));
      } finally {
        setLaunchingKey((cur) => (cur === item.key ? null : cur));
      }
    },
    [mpvAvailable, onError]
  );

  const openTrailer = useCallback(
    (url: string) => {
      if (onOpenTrailer) {
        onOpenTrailer(url);
        return;
      }
      api.openExternalURL(url).catch((e: any) => onError(String(e?.message ?? e)));
    },
    [onOpenTrailer, onError]
  );

  const openCredit = useCallback(
    (field: "director" | "cast", name: string) => {
      onSearch?.(`${field}:"${name}"`);
    },
    [onSearch]
  );

  const slides: HeroSlide[] = useMemo(
    () =>
      items.map((item) => {
        const enrich = enrichments[item.key];
        const isContinue = category === "continue-watching";
        const isShow = category === "tv-shows" || item.type === "show";
        const isEpisode = item.type === "episode";

        const title =
          isEpisode || isShow
            ? enrich?.title || item.title
            : enrich?.title || item.title;
        const subtitle =
          isEpisode && item.subtitle && item.subtitle !== title
            ? item.subtitle
            : undefined;

        const score = primaryScore(item, enrich);
        const audPct = audiencePercent(item, enrich);
        const certification = enrich?.certification || item.contentRating || undefined;
        const year = slideYearLabel(item, enrich) || undefined;
        const runtime = slideRuntimeLabel(category, item, enrich) || undefined;

        const genres =
          enrich?.genres && enrich.genres.length > 0
            ? enrich.genres
            : splitTags(item.genre);

        const directors =
          enrich?.directors && enrich.directors.length > 0
            ? enrich.directors
            : splitTags(item.director);
        const creators =
          enrich?.creators && enrich.creators.length > 0
            ? enrich.creators
            : [];
        const cast =
          enrich?.cast && enrich.cast.length > 0
            ? enrich.cast
            : splitTags(item.cast);

        let credit: HeroCredit | undefined;
        if (isShow || isEpisode) {
          if (creators.length > 0) {
            credit = { label: "Created by", field: "director", names: creators };
          } else if (directors.length > 0) {
            credit = { label: "Created by", field: "director", names: directors };
          }
        } else if (directors.length > 0) {
          credit = { label: "Directed by", field: "director", names: directors };
        }

        const network = enrich?.networks?.[0] || item.studio || "";
        const added = addedAgoLabel(item.addedAt);
        const viewed = relativeTimeFromUnix(item.lastViewedAt);

        let kicker = "Featured";
        let kickerMeta = "";
        if (isContinue) {
          kicker = item.inProgress ? "Continue Watching" : "Up Next";
          kickerMeta = [network || undefined, item.serverName || undefined]
            .filter(Boolean)
            .join(" · ");
        } else if (isShow) {
          kicker = showPitchKicker(item, enrich);
          kickerMeta = [network || undefined, added || undefined, item.serverName || undefined]
            .filter(Boolean)
            .join(" · ");
        } else {
          kicker = moviePitchKicker(item, enrich);
          kickerMeta = [added || undefined, item.serverName || undefined]
            .filter(Boolean)
            .join(" · ");
        }

        // For Continue Watching episodes, prefer the episode's own synopsis if
        // present, otherwise fall back to the show's enriched overview.
        const overview = isEpisode
          ? item.summary || enrich?.overview || undefined
          : enrich?.overview || item.summary || undefined;

        const progressCaption = isContinue || item.inProgress
          ? continueProgressCaption(item)
          : "";
        const progress =
          isContinue || item.inProgress
            ? {
                fraction: item.inProgress ? item.progressPct / 100 : 0,
                caption: progressCaption,
                footnote:
                  isContinue && viewed
                    ? `Last played ${viewed}${item.serverName ? ` · ${item.serverName}` : ""}`
                    : undefined,
              }
            : undefined;

        let thumbMeta = "";
        let thumbBadge: string | undefined;
        if (isContinue) {
          thumbMeta = progressCaption;
          thumbBadge = item.inProgress
            ? `${item.progressPct}%`
            : item.season > 0 && item.episode > 0
              ? `S${String(item.season).padStart(2, "0")}E${String(item.episode).padStart(2, "0")}`
              : "NEXT";
        } else if (isShow) {
          thumbMeta = [
            network || year,
            score > 0 ? `★ ${score.toFixed(1)}` : "",
            item.unwatchedCount > 0
              ? `${item.unwatchedCount} left`
              : `${item.episodeCount} eps`,
          ]
            .filter(Boolean)
            .join(" · ");
          thumbBadge =
            item.unwatchedCount > 0
              ? `${item.unwatchedCount} NEW`
              : enrich?.status === "Returning Series"
                ? "AIRING"
                : undefined;
        } else {
          thumbMeta = [
            year,
            score > 0 ? `★ ${score.toFixed(1)}` : "",
            runtime,
          ]
            .filter(Boolean)
            .join(" · ");
          thumbBadge =
            score >= 8.0
              ? `★ ${score.toFixed(1)}`
              : item.inProgress
                ? `${item.progressPct}%`
                : undefined;
        }

        return {
          id: `${category}:${item.key}`,
          ariaLabel: `Featured ${isShow ? "show" : isEpisode ? "episode" : "movie"} ${title}`,
          kicker,
          kickerMeta: kickerMeta || undefined,
          title,
          subtitle,
          logo: enrich?.logoURL || item.clearLogoURL || undefined,
          tagline: enrich?.tagline || item.tagline || undefined,
          overview,
          backdrop: enrich?.backdropURL || item.artURL || undefined,
          portraitPoster: enrich?.posterURL || item.thumbURL || undefined,
          fallbackArt: item.artURL || item.thumbURL || null,
          rating: score || undefined,
          audiencePct: audPct,
          certification,
          year,
          runtimeLabel: runtime,
          genres,
          credit,
          cast,
          progress,
          trailerUrl: youtubeTrailerUrl(enrich?.trailerKey),
          playLabel: item.playLabel || (item.playResume ? "Resume" : "Play"),
          playResume: item.playResume,
          playDisabled: item.playKeys.length === 0,
          playBusy: launchingKey === item.key,
          playTitle: mpvAvailable ? undefined : "mpv is not installed",
          thumbMeta: thumbMeta || undefined,
          thumbBadge,
          onPlay: () => {
            void playSlide(item);
          },
          onDetails: () => onSelect(cardStubFor(item)),
          onOpenCredit: onSearch ? openCredit : undefined,
          onOpenTrailer: openTrailer,
        };
      }),
    [
      items,
      enrichments,
      category,
      launchingKey,
      mpvAvailable,
      playSlide,
      onSelect,
      onSearch,
      openCredit,
      openTrailer,
    ]
  );

  if (slides.length === 0) return null;

  return (
    <HeroShowcase
      slides={slides}
      paused={paused}
      railLabel={RAIL_LABELS[category]}
      className="pb-7"
    />
  );
}
