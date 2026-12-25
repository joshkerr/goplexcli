import type { MediaCard } from "../lib/types";
import { LibrarySpotlight } from "./LibrarySpotlight";

/** Upgraded Continue Watching Hero Showcase: showcases up to 5 top in-progress
 * and next-up titles with full-bleed backdrops, logos, taglines, progress bars,
 * Resume/Details/Trailer CTAs, and an interactive bottom filmstrip. */
export function ResumeHero({
  paused = false,
  refreshKey = 0,
  mpvAvailable = true,
  onSelect,
  onSearch,
  onError,
  onOpenTrailer,
}: {
  paused?: boolean;
  refreshKey?: number;
  mpvAvailable?: boolean;
  onSelect: (card: MediaCard) => void;
  onSearch?: (query: string) => void;
  onError: (message: string) => void;
  onOpenTrailer?: (url: string) => void;
}) {
  return (
    <LibrarySpotlight
      category="continue-watching"
      paused={paused}
      refreshKey={refreshKey}
      mpvAvailable={mpvAvailable}
      onSelect={onSelect}
      onSearch={onSearch}
      onError={onError}
      onOpenTrailer={onOpenTrailer}
    />
  );
}
