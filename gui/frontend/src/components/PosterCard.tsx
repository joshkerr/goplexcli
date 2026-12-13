import { memo, useRef, useState } from "react";
import { isTapOnHidden } from "../lib/touch";
import type { MediaCard } from "../lib/types";
import { FilmIcon, StarIcon, StarOutlineIcon, TvIcon } from "./icons";

interface Props {
  media: MediaCard;
  source?: string;
  onClick: (media: MediaCard) => void;
  // posterHeight fixes the poster box height in px so every card is identical
  // regardless of the source image's aspect ratio. When omitted, the card falls
  // back to a 2:3 aspect ratio.
  posterHeight?: number;
  priority?: boolean;
  favorite?: boolean;
  onToggleFavorite?: (key: string) => void;
}

export const PosterCard = memo(function PosterCard({ media, source, onClick, posterHeight, priority = false, favorite = false, onToggleFavorite }: Props) {
  const [failed, setFailed] = useState<string[]>([]);
  const artwork = source && !failed.includes(source) ? source : media.thumbURL;
  const isShow = media.type === "show";
  const hiddenTap = useRef(false);
  const Placeholder = isShow ? TvIcon : FilmIcon;
  const subtitle =
    media.type === "show"
      ? `${media.episodeCount} episode${media.episodeCount === 1 ? "" : "s"}`
      : media.type === "episode"
      ? media.displayTitle
      : media.year > 0
      ? String(media.year)
      : "";

  return (
    <button
      onClick={() => onClick(media)}
      className="poster-tile group flex min-w-0 flex-col text-left focus:outline-none"
    >
      <div
        className={`relative w-full overflow-hidden rounded-xl bg-ink-600 shadow-card linux:shadow-none ring-1 ring-white/5 transition-transform duration-200 group-hover:-translate-y-1 group-hover:ring-accent/40 ${
          posterHeight ? "" : "aspect-[2/3]"
        }`}
        style={posterHeight ? { height: posterHeight } : undefined}
      >
        {artwork && !failed.includes(artwork) ? (
          <img
            src={artwork}
            alt={media.title}
            loading={priority ? "eager" : "lazy"}
            fetchPriority={priority ? "high" : "auto"}
            decoding="async"
            className="h-full w-full object-cover transition-transform duration-300 group-hover:scale-105"
            onError={() => setFailed((urls) => [...urls, artwork])}
          />
        ) : null}
        {(!artwork || failed.includes(artwork)) && (
          <div className="poster-placeholder flex h-full w-full flex-col items-center justify-center gap-3 px-4 text-center text-white/40">
            <Placeholder width={40} height={40} /><span className="line-clamp-3 text-sm text-white/80">{media.title}</span>
          </div>
        )}

        {/* Hover overlay */}
        <div className="absolute inset-0 bg-gradient-to-t from-black/70 via-transparent to-transparent opacity-0 transition-opacity duration-200 group-hover:opacity-100" />

        {/* New-episode count, set only on New Episodes show cards */}
        {media.newCount > 0 && (
          <div className="absolute left-2 top-2 rounded-full bg-accent px-2 py-0.5 text-[11px] font-semibold text-ink-900 shadow linux:shadow-none">
            {media.newCount} new
          </div>
        )}

        {/* Watched check. Plex resets viewOffset (and so progressPct) to 0 once
            an item is fully watched, only viewCount increments — so a
            completed item must be recognized via progressPct === 0 here, not
            just the near-100% case. */}
        {media.viewCount > 0 && (media.progressPct >= 95 || media.progressPct === 0) && (
          <div className="absolute right-2 top-2 flex h-6 w-6 items-center justify-center rounded-full bg-accent text-ink-900 shadow linux:shadow-none">
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
              <path d="M5 12l5 5L20 7" />
            </svg>
          </div>
        )}

        {/* Favorite star: always shown when favorited, revealed on hover
            otherwise. A span (not a nested button — the card itself is one)
            that swallows the click so toggling doesn't open the detail modal.
            A finger can't hover, so a tap where the hidden star sits is for
            the poster; the drawer has Favorite too. Episodes aren't
            favoritable; only movies and shows have a home in the Favorites
            sections. */}
        {media.type !== "episode" && onToggleFavorite && (
          <span
            role="button"
            title={favorite ? "Remove from favorites" : "Add to favorites"}
            onPointerDown={(e) => {
              hiddenTap.current = isTapOnHidden(e, getComputedStyle(e.currentTarget).opacity);
            }}
            onClick={(e) => {
              if (hiddenTap.current) return;
              e.stopPropagation();
              onToggleFavorite(media.key);
            }}
            className={`touch-target absolute bottom-2 right-2 flex h-7 w-7 items-center justify-center rounded-full bg-black/50 shadow linux:shadow-none transition-opacity hover:bg-black/70 ${
              favorite
                ? "text-accent opacity-100"
                : "text-white/80 opacity-0 group-hover:opacity-100"
            }`}
          >
            {favorite ? (
              <StarIcon width={15} height={15} />
            ) : (
              <StarOutlineIcon width={15} height={15} />
            )}
          </span>
        )}

        {/* Progress sliver */}
        {media.progressPct > 0 && media.progressPct < 95 && (
          <div className="absolute inset-x-0 bottom-0 h-1 bg-black/40">
            <div
              className="h-full bg-accent"
              style={{ width: `${media.progressPct}%` }}
            />
          </div>
        )}
      </div>

      <div className="mt-2 h-10 w-full px-0.5">
        <div className="truncate text-sm font-medium text-white/90 group-hover:text-white">
          {media.title}
        </div>
        {subtitle && (
          <div className="truncate text-xs text-white/40">{subtitle}</div>
        )}
      </div>
    </button>
  );
});
