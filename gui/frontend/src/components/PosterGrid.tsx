import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api } from "../lib/api";
import { gridColumns, posterSource, reflowScrollTop, type GridLayout } from "../lib/gridScroll";
import type { MediaCard } from "../lib/types";
import { PosterCard } from "./PosterCard";
import { ChevronDownIcon } from "./icons";

export type Position = GridLayout & { top: number };
interface Props {
  preference: number;
  onWidth: (width: number) => void;
  positions: Map<string, Position>;
  category: string;
  inset: number;
  scrollRequest: number;
  items: MediaCard[];
  loading: boolean;
  emptyMessage: string;
  onSelect: (media: MediaCard) => void;
  favorites: Set<string>;
  onToggleFavorite: (key: string) => void;
  /** Optional top-of-page marquee rendered inside the scroll container above
   *  the virtualized poster grid. Its rendered height is measured via
   *  ResizeObserver so virtualization and reflow stay exact. */
  hero?: ReactNode;
  /** Shows the A–Z jump rail along the trailing edge (enable on title-sorted grids). */
  showLetterRail?: boolean;
}

function initialLetter(title: string): string {
  const folded = title
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .trimStart();
  if (!folded) return "#";
  const ch = folded[0].toUpperCase();
  return ch >= "A" && ch <= "Z" ? ch : "#";
}

// Layout constants (kept in sync with the Tailwind classes below).
const GAP_X = 20; // column gap (gap-x-5)
const GAP_Y = 28; // row gap (gap-y-7)
const LABEL_H = 48; // title + subtitle area beneath each poster
const PAD_X = 32; // px-8
const OVERSCAN = 2; // extra rows rendered above/below the viewport
const PREFETCH_ROWS = 2; // warm the next rows while the browser is idle
const prefetchedPosters = new Set<string>();

/**
 * A windowed (virtualized) poster grid.
 *
 * Only the rows intersecting the viewport (plus overscan) are mounted, so a
 * 20k-item library renders a few dozen cards instead of 20k. Layout uses a real
 * CSS grid for the visible window with spacer divs above and below — so the
 * browser handles column widths, gaps and row heights (no manual absolute
 * positioning that can drift or overlap). The row height used for the spacers
 * is measured from the rendered grid so scrolling stays accurate.
 *
 * The parent should remount this (via `key`) when the dataset changes so the
 * scroll position resets.
 */
export const PosterGrid = memo(function PosterGrid({
  items: all, loading, emptyMessage, onSelect, favorites, onToggleFavorite,
  preference, onWidth, positions, category, inset, scrollRequest, hero,
  showLetterRail = false,
}: Props) {
  const hasHero = !!hero && all.length > 0;
  // Continue Watching places the #1 item front-and-center in the Hero Showcase;
  // the grid below carries the remaining items without duplicating #1.
  const items = useMemo(
    () => (category === "continue-watching" && hasHero ? all.slice(1) : all),
    [all, category, hasHero]
  );
  const [heroEl, setHeroEl] = useState<HTMLDivElement | null>(null);
  const [heroHeight, setHeroHeight] = useState(0);
  useLayoutEffect(() => {
    if (!heroEl || !hasHero) {
      setHeroHeight(0);
      return;
    }
    const measure = () => {
      const h = heroEl.offsetHeight;
      setHeroHeight((prev) => (Math.abs(prev - h) > 0.5 ? h : prev));
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(heroEl);
    return () => ro.disconnect();
  }, [heroEl, hasHero]);
  const PAD_Y = hasHero && heroHeight > 0 ? heroHeight : inset;
  const saved = useRef(positions.get(category));
  const previousRequest = useRef(scrollRequest);
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  const [dims, setDims] = useState({ width: 0, height: 0 });
  const [scrollTop, setScrollTop] = useState(0);
  const [measuredRowH, setMeasuredRowH] = useState(0);
  const rafRef = useRef<number | null>(null);
  const layoutRef = useRef<(GridLayout & { width: number }) | null>(null);

  // Measure the scroll container; re-measure on resize.
  useLayoutEffect(() => {
    if (!scrollEl) return;
    const measure = () =>
      setDims({ width: scrollEl.clientWidth, height: scrollEl.clientHeight });
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(scrollEl);
    return () => ro.disconnect();
  }, [scrollEl]);

  // Throttle scroll updates to one per animation frame. Read scrollTop when the
  // frame fires (not when scheduled) so a fast drag lands on the latest
  // position instead of a frame-stale one.
  const onScroll = () => {
    if (!scrollEl || rafRef.current != null ||
      scrollEl.clientWidth !== layoutRef.current?.width) return;
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = null;
      // A resize can temporarily clamp scrollTop before ResizeObserver has
      // updated the virtual rows. Don't replace the old anchor with that clamp.
      if (scrollEl.clientWidth !== layoutRef.current?.width) return;
      setScrollTop(scrollEl.scrollTop);
    });
  };
  useEffect(
    () => () => {
      if (rafRef.current != null) cancelAnimationFrame(rafRef.current);
    },
    []
  );

  const availWidth = Math.max(0, dims.width - PAD_X * 2);
  const { cols } = gridColumns(availWidth, preference);
  useLayoutEffect(() => { if (availWidth) onWidth(availWidth); }, [availWidth, onWidth]);
  useLayoutEffect(() => {
    if (previousRequest.current === scrollRequest) return;
    previousRequest.current = scrollRequest;
    saved.current = undefined;
    scrollEl?.scrollTo({ top: 0, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
  }, [scrollRequest, scrollEl]);
  const cardW = (availWidth - (cols - 1) * GAP_X) / cols;
  // Spacer row height: use the value measured from the real grid once we have
  // it, otherwise estimate from the card width so the first frame is close.
  const estRowH = Math.round(cardW * 1.5) + LABEL_H + GAP_Y;
  const rowH = measuredRowH > 0 ? measuredRowH : estRowH;

  // Reflow around the visible item before calculating the rendered window.
  // Restoring just the old pixel offset would jump to different posters when
  // the details pane changes the column count.
  const restore = !loading && dims.width > 0 && all.length ? saved.current : undefined;
  const previousLayout = layoutRef.current;
  const layoutChanged = previousLayout !== null &&
    (previousLayout.width !== dims.width ||
      previousLayout.cols !== cols || previousLayout.rowH !== rowH);
  const viewportTop = restore ? reflowScrollTop(restore.top, restore, { cols, rowH }, PAD_Y) : layoutChanged
    ? reflowScrollTop(scrollTop, previousLayout, { cols, rowH }, PAD_Y)
    : scrollTop;

  useLayoutEffect(() => {
    // Wait for the new columns' actual row height before committing the
    // anchor. An intermediate layout can clamp scrolling near the bottom.
    const card = gridRef.current?.children[0] as HTMLElement | undefined;
    if (scrollEl?.clientWidth !== dims.width ||
      (card && Math.abs(card.offsetHeight + GAP_Y - rowH) > 0.5)) return;
    layoutRef.current = { cols, rowH, width: dims.width };
    if (!scrollEl || (!layoutChanged && !restore)) return;
    saved.current = undefined;
    scrollEl.scrollTop = viewportTop;
    setScrollTop(scrollEl.scrollTop);
  }, [scrollEl, dims.width, cols, rowH, layoutChanged, viewportTop, restore]);

  useLayoutEffect(() => {
    if (!scrollEl || !dims.width || loading || saved.current) return;
    if (category !== "search" && all.length) positions.set(category, { top: scrollEl.scrollTop, cols, rowH });
    const main = scrollEl.closest("main");
    main?.style.setProperty("--collapse", String(Math.max(0, Math.min(1, scrollEl.scrollTop / 60))));
  }, [scrollEl, dims.width, scrollTop, loading, category, positions, cols, rowH, all.length]);

  const source = (url: string) => posterSource(url, cardW, window.devicePixelRatio);

  const rowCount = Math.ceil(items.length / cols);
  const firstRow = Math.max(
    0,
    Math.min(rowCount - 1, Math.floor((viewportTop - PAD_Y) / rowH) - OVERSCAN)
  );
  const lastRow = Math.min(
    rowCount - 1,
    Math.floor((viewportTop - PAD_Y + dims.height) / rowH) + OVERSCAN
  );

  const ready = dims.width > 0 && !loading && items.length > 0;
  const startIdx = ready ? firstRow * cols : 0;
  const endIdx = ready ? Math.min(items.length - 1, (lastRow + 1) * cols - 1) : -1;
  const visible = ready ? items.slice(startIdx, endIdx + 1) : [];
  const viewportFirstRow = Math.max(0, Math.floor((viewportTop - PAD_Y) / rowH));
  const viewportLastRow = Math.min(
    rowCount - 1,
    Math.floor((viewportTop - PAD_Y + dims.height) / rowH)
  );

  // Once scrolling settles, warm the posters across the rendered window (plus a
  // couple of rows ahead) via the backend pool. Because the backend transcodes
  // on its own connection pool — not the browser's ~6-per-origin cap — a far
  // jump-scroll fills the whole window in parallel instead of six at a time, and
  // singleflight dedupes against the browser's own image requests. The effect
  // re-runs as the window changes; the 120ms debounce means a fast drag only
  // warms where it lands, not every position swept through.
  useEffect(() => {
    if (!ready) return;
    const from = startIdx;
    const to = Math.min(items.length, endIdx + 1 + cols * PREFETCH_ROWS);
    const id = window.setTimeout(() => {
      const urls: string[] = [];
      for (let i = from; i < to; i++) {
        const src = source(items[i].thumbURL);
        if (!src || prefetchedPosters.has(src)) continue;
        if (prefetchedPosters.size >= 800) prefetchedPosters.clear();
        prefetchedPosters.add(src);
        urls.push(src);
      }
      if (urls.length > 0) api.warmPosters(urls).catch(() => {});
    }, 120);
    return () => window.clearTimeout(id);
  }, [ready, all, startIdx, endIdx, cols, cardW]);

  // Spacer heights above/below the rendered window.
  const topPad = PAD_Y + firstRow * rowH;
  const bottomPad = Math.max(0, (rowCount - 1 - lastRow) * rowH) + 28;

  // Measure the actual rendered row height (poster + label + row gap) so the
  // spacers — and therefore the scrollbar — stay accurate. Guarded so it only
  // updates on a real change (prevents an update loop).
  useLayoutEffect(() => {
    const el = gridRef.current;
    if (!el || el.children.length === 0 || scrollEl?.clientWidth !== dims.width) return;
    const cardH = (el.children[0] as HTMLElement).offsetHeight;
    const stride = cardH + GAP_Y;
    setMeasuredRowH((prev) => (Math.abs(prev - stride) > 0.5 ? stride : prev));
  }, [scrollEl, dims.width, cols, visible.length, loading, all.length]);

  // Precompute A–Z letter buckets once per items change when the rail is active.
  const letterIndex = useMemo(() => {
    if (!showLetterRail || loading || items.length < 20) {
      return { letters: [] as string[], firstByLetter: new Map<string, number>() };
    }
    const letters: string[] = [];
    const firstByLetter = new Map<string, number>();
    for (let i = 0; i < items.length; i++) {
      const ch = initialLetter(items[i].title);
      if (!firstByLetter.has(ch)) {
        firstByLetter.set(ch, i);
        letters.push(ch);
      }
    }
    return { letters, firstByLetter };
  }, [showLetterRail, loading, items]);

  const [activeLetter, setActiveLetter] = useState<string | null>(null);
  const railDraggingRef = useRef(false);
  const letterTimerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (letterTimerRef.current != null) window.clearTimeout(letterTimerRef.current);
    },
    []
  );

  const jumpToLetter = (letter: string, holdPill = false) => {
    const idx = letterIndex.firstByLetter.get(letter);
    if (idx == null || !scrollEl) return;
    const row = Math.floor(idx / cols);
    const targetTop = Math.max(0, PAD_Y + row * rowH - inset);
    scrollEl.scrollTop = targetTop;
    setScrollTop(scrollEl.scrollTop);
    setActiveLetter(letter);
    if (letterTimerRef.current != null) window.clearTimeout(letterTimerRef.current);
    if (!holdPill) {
      letterTimerRef.current = window.setTimeout(() => setActiveLetter(null), 500);
    }
  };

  const letterFromPointer = (el: HTMLElement, clientY: number): string | null => {
    const rect = el.getBoundingClientRect();
    if (rect.height <= 0 || letterIndex.letters.length === 0) return null;
    const ratio = Math.max(0, Math.min(0.9999, (clientY - rect.top) / rect.height));
    const idx = Math.floor(ratio * letterIndex.letters.length);
    return letterIndex.letters[idx] ?? null;
  };

  return (
    <>
    <div data-poster-grid ref={setScrollEl} onScroll={onScroll} className="h-full overflow-y-auto" style={{ overflowAnchor: "none", scrollPaddingTop: inset }}>
      {loading ? (
        <div className="px-8" style={{ paddingTop: inset }}>
          <div className="grid grid-cols-[repeat(auto-fill,minmax(160px,1fr))] gap-x-5 gap-y-7">
            {Array.from({ length: 24 }).map((_, i) => (
              <div key={i} className="flex flex-col">
                <div className="aspect-[2/3] w-full animate-pulse rounded-xl bg-ink-600/60" />
                <div className="mt-2 h-3 w-3/4 animate-pulse rounded bg-ink-600/60" />
              </div>
            ))}
          </div>
        </div>
      ) : all.length === 0 ? (
        <div className="flex h-full flex-col items-center justify-center px-8 text-center">
          <div className="text-base font-medium text-white/60">
            {emptyMessage}
          </div>
        </div>
      ) : (
        <>
          {hasHero && (
            <div ref={setHeroEl} className="hero-slot" style={{ paddingTop: inset }}>
              {hero}
            </div>
          )}
          <div style={{ height: hasHero ? Math.max(0, firstRow * rowH) : topPad }} />
          <div
            ref={gridRef}
            className="grid px-8"
            style={{
              gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`,
              columnGap: GAP_X,
              rowGap: GAP_Y,
            }}
          >
            {visible.map((item, i) => (
              <PosterCard
                key={item.key}
                media={item}
                source={source(item.thumbURL)}
                onClick={onSelect}
                favorite={favorites.has(item.key)}
                onToggleFavorite={onToggleFavorite}
                priority={
                  Math.floor((startIdx + i) / cols) >= viewportFirstRow &&
                  Math.floor((startIdx + i) / cols) <= viewportLastRow
                }
              />
            ))}
          </div>
          <div style={{ height: bottomPad }} />
        </>
      )}
    </div>
    {letterIndex.letters.length >= 4 && (
      <nav
        aria-label="Jump to letter"
        className="glass-float absolute right-2 top-1/2 z-10 flex -translate-y-1/2 select-none flex-col items-center rounded-full px-1 py-1.5"
        onPointerDown={(e) => {
          railDraggingRef.current = true;
          e.currentTarget.setPointerCapture(e.pointerId);
          const l = letterFromPointer(e.currentTarget, e.clientY);
          if (l) jumpToLetter(l, true);
        }}
        onPointerMove={(e) => {
          if (!railDraggingRef.current) return;
          const l = letterFromPointer(e.currentTarget, e.clientY);
          if (l && l !== activeLetter) jumpToLetter(l, true);
        }}
        onPointerUp={() => {
          railDraggingRef.current = false;
          if (letterTimerRef.current != null) window.clearTimeout(letterTimerRef.current);
          letterTimerRef.current = window.setTimeout(() => setActiveLetter(null), 350);
        }}
        onPointerCancel={() => {
          railDraggingRef.current = false;
          setActiveLetter(null);
        }}
      >
        {letterIndex.letters.map((letter) => (
          <button
            key={letter}
            type="button"
            tabIndex={0}
            aria-label={`Jump to ${letter}`}
            onClick={(e) => {
              e.stopPropagation();
              jumpToLetter(letter);
            }}
            className={`flex h-4 w-4 items-center justify-center rounded-full text-[10px] font-semibold leading-none transition-colors ${
              activeLetter === letter
                ? "bg-accent text-ink-950"
                : "text-white/60 hover:text-white"
            }`}
          >
            {letter}
          </button>
        ))}
      </nav>
    )}
    {activeLetter && (
      <div
        aria-hidden="true"
        className="glass-float pointer-events-none absolute right-11 top-1/2 z-20 grid h-14 w-14 -translate-y-1/2 place-items-center rounded-full text-2xl font-bold text-accent"
      >
        {activeLetter}
      </div>
    )}
    {scrollTop > 120 && (
      <button aria-label="Back to top" className="glass-float absolute bottom-5 right-9 z-10 grid h-10 w-10 place-items-center rounded-full"
        onClick={() => scrollEl?.scrollTo({ top: 0, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" })}>
        <ChevronDownIcon className="rotate-180" />
      </button>
    )}
    </>
  );
});
