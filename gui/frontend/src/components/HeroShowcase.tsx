import { useEffect, useState } from "react";
import { isSecondaryClick } from "../lib/touch";
import { ChevronLeft, ExternalLinkIcon, FilmIcon, PlayIcon, ResumeIcon, Spinner } from "./icons";

export interface HeroCredit {
  label: string;
  field: "director" | "cast";
  names: string[];
}

export interface HeroSlide {
  id: string;
  ariaLabel: string;
  /** Editorial marketing hook ("New & Acclaimed", "Just Added", "Continue Watching"). */
  kicker: string;
  /** Secondary context next to the kicker ("Added 2 days ago · HomePlex"). */
  kickerMeta?: string;
  /** Display title — used for accessibility and fallback when no logo exists. */
  title: string;
  /** Optional subtitle (e.g. episode title on Continue Watching). */
  subtitle?: string;
  /** Transparent title-treatment logo PNG (TMDB logo or Plex clearLogo). */
  logo?: string;
  /** Marketing tagline pull-quote. */
  tagline?: string;
  /** Synopsis hook. */
  overview?: string;
  /** Full-bleed widescreen backdrop (TMDB w1280 or Plex art). */
  backdrop?: string;
  /** Portrait 2:3 theatrical poster (TMDB w500 or Plex poster). */
  portraitPoster?: string;
  /** Fallback art when primary backdrop is absent or fails to load. */
  fallbackArt?: string | null;
  /** Primary 0-10 score (TMDB or Plex rating). */
  rating?: number;
  /** Optional distinct audience percentage (0-100) from Plex audienceRating. */
  audiencePct?: number | null;
  certification?: string;
  year?: string;
  runtimeLabel?: string;
  genres?: string[];
  credit?: HeroCredit;
  cast?: string[];
  progress?: {
    fraction: number;
    caption: string;
    footnote?: string;
  };
  trailerUrl?: string | null;
  playLabel: string;
  playResume?: boolean;
  playDisabled?: boolean;
  playBusy?: boolean;
  playTitle?: string;
  /** Secondary text shown on the bottom spotlight filmstrip card. */
  thumbMeta?: string;
  /** Short badge on the filmstrip card (e.g. "4 NEW", "45%", "★ 8.6"). */
  thumbBadge?: string;
  onPlay: () => void;
  onDetails: () => void;
  onOpenCredit?: (field: "director" | "cast", name: string) => void;
  onOpenTrailer?: (url: string) => void;
}

const AUTO_ADVANCE_MS = 9500;

/** Cinema-grade marquee hero for the top of Continue, Movies, and TV Shows.
 * Renders a full-bleed backdrop, official title logo (or bold display title),
 * tagline, acclaim & specs, synopsis, clickable credits, large framed poster,
 * primary Play/Details/Trailer CTAs, and an interactive bottom filmstrip. */
export default function HeroShowcase({
  slides,
  paused = false,
  railLabel = "Featured titles",
  className = "pb-7",
}: {
  slides: HeroSlide[];
  /** Pause auto-advance (e.g. while the right-side detail drawer is open). */
  paused?: boolean;
  /** Accessible label for the bottom spotlight picker rail. */
  railLabel?: string;
  className?: string;
}) {
  const [activeId, setActiveId] = useState<string>(() => slides[0]?.id ?? "");
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [reducedMotion, setReducedMotion] = useState(false);
  const [failedLogos, setFailedLogos] = useState<Set<string>>(() => new Set());
  const [failedBackdrops, setFailedBackdrops] = useState<Set<string>>(() => new Set());
  const [failedPosters, setFailedPosters] = useState<Set<string>>(() => new Set());

  useEffect(() => {
    const mq = window.matchMedia?.("(prefers-reduced-motion: reduce)");
    if (!mq) return;
    setReducedMotion(mq.matches);
    const onChange = () => setReducedMotion(mq.matches);
    mq.addEventListener?.("change", onChange);
    return () => mq.removeEventListener?.("change", onChange);
  }, []);

  const activeIndex = Math.max(
    0,
    slides.findIndex((s) => s.id === activeId)
  );
  const slide = slides[activeIndex];

  useEffect(() => {
    if (!slide) return;
    if (slide.id !== activeId) setActiveId(slide.id);
  }, [slide, activeId]);

  const shouldAutoAdvance =
    slides.length > 1 && !paused && !hovered && !focused && !reducedMotion;

  useEffect(() => {
    if (!shouldAutoAdvance) return;
    const timer = window.setTimeout(() => {
      const next = slides[(activeIndex + 1) % slides.length];
      if (next) setActiveId(next.id);
    }, AUTO_ADVANCE_MS);
    return () => window.clearTimeout(timer);
  }, [shouldAutoAdvance, activeIndex, slides]);

  if (!slide) return null;

  const step = (delta: number) => {
    if (slides.length <= 1) return;
    const nextIdx = (activeIndex + delta + slides.length) % slides.length;
    setActiveId(slides[nextIdx].id);
  };

  const markFailed = (
    setter: React.Dispatch<React.SetStateAction<Set<string>>>,
    url: string
  ) => {
    setter((prev) => {
      if (prev.has(url)) return prev;
      const next = new Set(prev);
      next.add(url);
      return next;
    });
  };

  const backdropSrc =
    slide.backdrop && !failedBackdrops.has(slide.backdrop)
      ? slide.backdrop
      : slide.fallbackArt && !failedBackdrops.has(slide.fallbackArt)
        ? slide.fallbackArt
        : null;

  const portraitSrc =
    slide.portraitPoster && !failedPosters.has(slide.portraitPoster)
      ? slide.portraitPoster
      : null;

  const logoSrc =
    slide.logo && !failedLogos.has(slide.logo) ? slide.logo : null;

  const trailerUrl = slide.trailerUrl || null;

  const hasAcclaim =
    (slide.rating != null && slide.rating > 0) ||
    (slide.audiencePct != null && slide.audiencePct > 0) ||
    !!slide.certification ||
    !!slide.year ||
    !!slide.runtimeLabel ||
    (slide.genres != null && slide.genres.length > 0);

  return (
    <div className={`hero-shelf px-8 ${className}`} onClick={(e) => e.stopPropagation()}>
      <section
        aria-label={slide.ariaLabel}
        className="hero-stage relative overflow-hidden rounded-[28px] bg-ink-800"
        onMouseEnter={() => setHovered(true)}
        onMouseLeave={() => setHovered(false)}
        onFocus={() => setFocused(true)}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
            setFocused(false);
          }
        }}
        onContextMenu={(e) => {
          e.preventDefault();
          if (isSecondaryClick(e) && !slide.playDisabled && !slide.playBusy) {
            slide.onPlay();
          }
        }}
      >
        {/* Full-bleed atmospheric backdrop */}
        <div className="hero-backdrop-wrap pointer-events-none absolute inset-0 overflow-hidden">
          {backdropSrc ? (
            <img
              key={backdropSrc}
              src={backdropSrc}
              alt=""
              draggable={false}
              onError={() => markFailed(setFailedBackdrops, backdropSrc)}
              className="hero-backdrop-img h-full w-full object-cover object-[center_22%]"
            />
          ) : (
            <div className="hero-backdrop-fallback h-full w-full" />
          )}
          <div className="hero-scrim-left absolute inset-0" />
          <div className="hero-scrim-bottom absolute inset-0" />
          <div className="hero-spotlight-glow absolute inset-0" />
        </div>

        {/* Slide switcher arrows & index pill */}
        {slides.length > 1 && (
          <div className="absolute right-5 top-5 z-20 flex items-center gap-1.5 rounded-full border border-white/15 bg-black/55 p-1 text-xs text-white/80 shadow-lg linux:shadow-none">
            <button
              type="button"
              onClick={() => step(-1)}
              aria-label="Previous featured title"
              className="touch-target relative grid h-7 w-7 place-items-center rounded-full text-white/80 transition hover:bg-white/15 hover:text-white"
            >
              <ChevronLeft width={16} height={16} />
            </button>
            <span className="min-w-[2.5rem] text-center font-medium tabular-nums text-white/80">
              {activeIndex + 1} / {slides.length}
            </span>
            <button
              type="button"
              onClick={() => step(1)}
              aria-label="Next featured title"
              className="touch-target relative grid h-7 w-7 place-items-center rounded-full text-white/80 transition hover:bg-white/15 hover:text-white"
            >
              <ChevronLeft width={16} height={16} className="rotate-180" />
            </button>
          </div>
        )}

        {/* Main theatrical body: left marketing pitch + right large poster */}
        <div className="hero-body relative z-10 flex items-end justify-between gap-8">
          <div className="hero-copy flex min-w-0 max-w-2xl flex-1 flex-col items-start">
            {/* Editorial hook kicker */}
            <div className="mb-3 flex flex-wrap items-center gap-2.5">
              <span className="inline-flex items-center gap-1.5 rounded-full border border-accent-soft/35 bg-accent/20 px-3 py-1 text-[11px] font-bold uppercase tracking-[0.16em] text-amber-100 shadow-sm linux:shadow-none">
                <span
                  className="h-1.5 w-1.5 rounded-full bg-accent-soft shadow-[0_0_8px_#f5c451]"
                  aria-hidden="true"
                />
                {slide.kicker}
              </span>
              {slide.kickerMeta && (
                <span className="truncate text-xs font-medium text-white/75">
                  {slide.kickerMeta}
                </span>
              )}
            </div>

            {/* Official title logo (TMDB or Plex clearLogo) or bold display title */}
            {logoSrc ? (
              <h2 className="hero-title-logo mb-2.5 max-w-full" title={slide.title}>
                <span className="sr-only">{slide.title}</span>
                <img
                  src={logoSrc}
                  alt={slide.title}
                  draggable={false}
                  onError={() => markFailed(setFailedLogos, logoSrc)}
                  className="hero-logo-img max-h-[82px] w-auto max-w-[min(100%,420px)] object-contain object-left drop-shadow-[0_10px_24px_rgba(0,0,0,0.8)]"
                />
              </h2>
            ) : (
              <h2
                className="hero-display-title mb-2 line-clamp-2 max-w-full break-words font-extrabold leading-[1.04] tracking-tight text-white drop-shadow-[0_6px_24px_rgba(0,0,0,0.65)]"
                title={slide.title}
              >
                {slide.title}
              </h2>
            )}

            {slide.subtitle && (
              <p className="mb-2 max-w-full truncate text-base font-semibold text-white/90">
                {slide.subtitle}
              </p>
            )}

            {slide.tagline && (
              <p className="mb-3 max-w-xl text-[15px] font-medium italic leading-snug text-amber-200/95 drop-shadow">
                “{slide.tagline}”
              </p>
            )}

            {/* Acclaim & specs row */}
            {hasAcclaim && (
              <div className="mb-3.5 flex flex-wrap items-center gap-2 text-xs font-medium text-white/85">
                {slide.rating != null && slide.rating > 0 && (
                  <span
                    className="inline-flex items-center gap-1 rounded-full border border-accent-soft/30 bg-black/55 px-2.5 py-0.5 font-semibold tabular-nums text-accent-soft"
                    title={`Rating: ${slide.rating.toFixed(1)} / 10`}
                  >
                    <span aria-hidden="true">★</span>
                    {slide.rating.toFixed(1)}
                  </span>
                )}
                {slide.audiencePct != null && slide.audiencePct > 0 && (
                  <span
                    className="inline-flex items-center gap-1 rounded-full border border-white/15 bg-black/55 px-2.5 py-0.5 font-semibold tabular-nums text-white/90"
                    title={`Audience score: ${slide.audiencePct}%`}
                  >
                    {slide.audiencePct}% Audience
                  </span>
                )}
                {slide.certification && (
                  <span className="rounded border border-white/30 bg-black/45 px-1.5 py-0.5 text-[11px] font-semibold tracking-wider text-white/90">
                    {slide.certification}
                  </span>
                )}
                {slide.year && (
                  <span className="tabular-nums text-white/85">{slide.year}</span>
                )}
                {slide.runtimeLabel && (
                  <>
                    <span className="text-white/35" aria-hidden="true">·</span>
                    <span className="text-white/85">{slide.runtimeLabel}</span>
                  </>
                )}
                {slide.genres && slide.genres.length > 0 && (
                  <>
                    <span className="text-white/35" aria-hidden="true">·</span>
                    <span className="truncate text-white/75">
                      {slide.genres.slice(0, 3).join(" · ")}
                    </span>
                  </>
                )}
              </div>
            )}

            {/* Synopsis hook */}
            {slide.overview && (
              <p className="mb-3.5 line-clamp-3 max-w-xl text-[14px] leading-relaxed text-white/85 drop-shadow-[0_2px_10px_rgba(0,0,0,0.6)]">
                {slide.overview}
              </p>
            )}

            {/* Filmmaker + billed cast (clickable to field-scoped search) */}
            {(slide.credit?.names.length || slide.cast?.length) ? (
              <div className="mb-4 flex max-w-xl flex-wrap items-center gap-x-2 gap-y-1 text-xs text-white/70">
                {slide.credit && slide.credit.names.length > 0 && (
                  <span className="inline-flex flex-wrap items-center gap-1">
                    <span className="text-white/50">{slide.credit.label}</span>
                    {slide.credit.names.slice(0, 2).map((name, i) => (
                      <span key={name} className="inline-flex items-center">
                        {i > 0 && <span className="mr-1 text-white/40">,</span>}
                        {slide.onOpenCredit ? (
                          <button
                            type="button"
                            onClick={() => slide.onOpenCredit?.(slide.credit!.field, name)}
                            className="font-medium text-white/90 underline-offset-2 transition hover:text-accent-soft hover:underline"
                          >
                            {name}
                          </button>
                        ) : (
                          <span className="font-medium text-white/90">{name}</span>
                        )}
                      </span>
                    ))}
                  </span>
                )}
                {slide.credit?.names.length && slide.cast?.length ? (
                  <span className="text-white/35" aria-hidden="true">·</span>
                ) : null}
                {slide.cast && slide.cast.length > 0 && (
                  <span className="inline-flex flex-wrap items-center gap-1">
                    <span className="text-white/50">Starring</span>
                    {slide.cast.slice(0, 3).map((name, i) => (
                      <span key={name} className="inline-flex items-center">
                        {i > 0 && <span className="mr-1 text-white/40">,</span>}
                        {slide.onOpenCredit ? (
                          <button
                            type="button"
                            onClick={() => slide.onOpenCredit?.("cast", name)}
                            className="font-medium text-white/90 underline-offset-2 transition hover:text-accent-soft hover:underline"
                          >
                            {name}
                          </button>
                        ) : (
                          <span className="font-medium text-white/90">{name}</span>
                        )}
                      </span>
                    ))}
                  </span>
                )}
              </div>
            ) : null}

            {/* Resume progress bar (Continue Watching / in-progress) */}
            {slide.progress && (
              <div className="mb-4 w-full max-w-sm">
                <div className="mb-1.5 flex items-center justify-between gap-2 text-xs text-white/80">
                  <span className="truncate font-medium">{slide.progress.caption}</span>
                  {slide.progress.fraction > 0 && (
                    <span className="shrink-0 tabular-nums text-accent-soft">
                      {Math.round(slide.progress.fraction * 100)}%
                    </span>
                  )}
                </div>
                {slide.progress.fraction > 0 && (
                  <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/20">
                    <div
                      className="h-full rounded-full bg-gradient-to-r from-accent to-accent-soft shadow-[0_0_12px_rgba(245,196,81,0.75)]"
                      style={{
                        width: `${Math.max(2, Math.round(slide.progress.fraction * 100))}%`,
                      }}
                    />
                  </div>
                )}
              </div>
            )}

            {/* Primary CTA row */}
            <div className="flex flex-wrap items-center gap-3">
              <button
                type="button"
                disabled={slide.playDisabled || slide.playBusy}
                onClick={slide.onPlay}
                title={slide.playTitle}
                className="hero-play-btn inline-flex h-11 items-center justify-center gap-2 rounded-full bg-accent px-6 text-sm font-semibold text-ink-900 shadow-[0_10px_28px_-4px_rgba(229,160,13,0.6)] linux:shadow-none ring-1 ring-inset ring-amber-200/40 transition-colors hover:bg-accent-soft disabled:cursor-not-allowed disabled:opacity-50"
              >
                {slide.playBusy ? (
                  <Spinner className="h-4 w-4" />
                ) : slide.playResume ? (
                  <ResumeIcon width={16} height={16} />
                ) : (
                  <PlayIcon width={16} height={16} />
                )}
                <span>{slide.playBusy ? "Starting…" : slide.playLabel}</span>
              </button>
              <button
                type="button"
                onClick={slide.onDetails}
                className="glass-control inline-flex h-11 items-center justify-center border border-white/15 bg-black/45 px-5 text-sm font-medium text-white transition hover:border-white/30 hover:bg-white/15"
              >
                Details
              </button>
              {trailerUrl && slide.onOpenTrailer && (
                <button
                  type="button"
                  onClick={() => slide.onOpenTrailer?.(trailerUrl)}
                  title="Watch official trailer on YouTube"
                  className="glass-control inline-flex h-11 items-center justify-center gap-2 border border-white/15 bg-black/45 px-4 text-sm font-medium text-white/90 transition hover:border-white/30 hover:bg-white/15"
                >
                  <FilmIcon width={16} height={16} className="text-accent-soft" />
                  <span>Trailer</span>
                  <ExternalLinkIcon width={14} height={14} className="text-white/55" />
                </button>
              )}
            </div>

            {slide.progress?.footnote && (
              <p className="mt-3.5 max-w-full truncate text-xs text-white/65">
                {slide.progress.footnote}
              </p>
            )}
          </div>

          {/* Right side: Large framed theatrical poster */}
          {(portraitSrc || slide.fallbackArt) && (
            <div className="hero-poster-col shrink-0">
              <button
                type="button"
                onClick={slide.onDetails}
                onContextMenu={(e) => {
                  e.preventDefault();
                  e.stopPropagation();
                  if (isSecondaryClick(e) && !slide.playDisabled && !slide.playBusy) {
                    slide.onPlay();
                  }
                }}
                aria-label={`Open details for ${slide.title}`}
                title={`${slide.title} — click for details, right-click to play`}
                className={`hero-poster-frame group relative block overflow-hidden rounded-2xl bg-ink-900 shadow-[0_24px_56px_-12px_rgba(0,0,0,0.88)] linux:shadow-none ring-1 ring-white/25 transition duration-300 hover:-translate-y-1 hover:ring-accent-soft/70 ${
                  portraitSrc ? "hero-poster-portrait" : "hero-poster-wide"
                }`}
              >
                <img
                  key={portraitSrc ?? slide.fallbackArt ?? ""}
                  src={portraitSrc ?? slide.fallbackArt ?? ""}
                  alt={slide.title}
                  draggable={false}
                  onError={() => {
                    if (portraitSrc) markFailed(setFailedPosters, portraitSrc);
                  }}
                  className="h-full w-full object-cover transition duration-500 group-hover:scale-[1.03]"
                />
                <div
                  className="pointer-events-none absolute inset-0 rounded-2xl ring-1 ring-inset ring-white/15"
                  aria-hidden="true"
                />
              </button>
            </div>
          )}
        </div>

        {/* Bottom interactive marquee filmstrip (when 2+ featured titles) */}
        {slides.length > 1 && (
          <div
            className="hero-rail relative z-10 border-t border-white/10 bg-black/50 px-5 py-3.5"
            role="tablist"
            aria-label={railLabel}
          >
            <div
              className="hero-rail-grid grid gap-3"
              style={{ ["--rail-cols" as string]: Math.min(slides.length, 5) }}
            >
              {slides.map((item, idx) => {
                const active = idx === activeIndex;
                const thumb =
                  (item.backdrop && !failedBackdrops.has(item.backdrop) && item.backdrop) ||
                  (item.fallbackArt && !failedBackdrops.has(item.fallbackArt) && item.fallbackArt) ||
                  (item.portraitPoster && !failedPosters.has(item.portraitPoster) && item.portraitPoster) ||
                  null;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    onClick={() => setActiveId(item.id)}
                    onDoubleClick={() => {
                      if (!item.playDisabled && !item.playBusy) item.onPlay();
                    }}
                    onContextMenu={(e) => {
                      e.preventDefault();
                      e.stopPropagation();
                      if (isSecondaryClick(e) && !item.playDisabled && !item.playBusy) {
                        item.onPlay();
                      }
                    }}
                    title={`${item.title} — click to feature, double-click or right-click to play`}
                    className={`hero-rail-card group relative overflow-hidden rounded-xl text-left transition duration-200 ${
                      active
                        ? "bg-white/10 shadow-[0_8px_24px_-6px_rgba(229,160,13,0.45)] linux:shadow-none ring-2 ring-accent-soft"
                        : "opacity-75 ring-1 ring-white/12 hover:opacity-100 hover:ring-white/30"
                    }`}
                  >
                    <div className="relative aspect-[16/9] w-full overflow-hidden bg-ink-800">
                      {thumb ? (
                        <img
                          src={thumb}
                          alt=""
                          draggable={false}
                          className="h-full w-full object-cover transition duration-300 group-hover:scale-105"
                        />
                      ) : (
                        <div className="poster-placeholder h-full w-full" />
                      )}
                      <div className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/30 to-transparent" />
                      {item.thumbBadge && (
                        <span className="absolute right-1.5 top-1.5 rounded-full bg-black/75 px-2 py-0.5 text-[10px] font-bold tracking-wide text-accent-soft ring-1 ring-white/15">
                          {item.thumbBadge}
                        </span>
                      )}
                      <div className="absolute inset-x-0 bottom-0 p-2.5">
                        <div className="truncate text-xs font-semibold text-white drop-shadow">
                          {item.title}
                        </div>
                        {item.thumbMeta && (
                          <div className="truncate text-[11px] text-white/70">
                            {item.thumbMeta}
                          </div>
                        )}
                      </div>
                      {active && shouldAutoAdvance && (
                        <div className="absolute inset-x-0 bottom-0 h-[2.5px] bg-white/15">
                          <div
                            key={`${item.id}-${activeIndex}`}
                            className="hero-rail-progress h-full bg-accent-soft"
                            style={{ animationDuration: `${AUTO_ADVANCE_MS}ms` }}
                          />
                        </div>
                      )}
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
