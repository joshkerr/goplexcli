import { useCallback, useEffect, useState } from "react";
import type { BrowseChoices, Category, Filters } from "../lib/types";
import { gridColumns } from "../lib/gridScroll";
import Select from "./Select";
import { CloseIcon } from "./icons";

export const emptyFilters: Filters = { genre: "", watch: "", server: "", addedDays: 0, year: 0, minRating: 0, language: "" };
const watchLabels: Record<string,string> = { progress: "In progress", watched: "Watched", unwatched: "Unwatched" };
const languageName = (tag: string) => {
  try { return new Intl.DisplayNames(["en"], { type: "language" }).of(tag) || tag; }
  catch { return tag; }
};

export function useBrowseControls(category: Category, enabled: boolean) {
  const [width, setWidth] = useState(0);
  const [preference, setPreference] = useState(() => {
    try { return Math.max(0, parseInt(localStorage.getItem("goplex:columns") || "0") || 0); }
    catch { return 0; }
  });
  const layout = gridColumns(width, preference);
  const choose = useCallback((cols: number) => {
    setPreference(cols);
    try { localStorage.setItem("goplex:columns", String(cols)); } catch { /* Session only. */ }
  }, []);
  useEffect(() => {
    if (!enabled) return;
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey ||
          (e.target as HTMLElement)?.closest("input,textarea,select,[contenteditable=true],[role=dialog]")) return;
      const step = ["+", "="].includes(e.key) ? -1 : ["-", "_"].includes(e.key) ? 1 : 0;
      if (!step) return;
      e.preventDefault();
      choose(Math.min(layout.max, Math.max(layout.min, layout.cols + step)));
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [enabled, layout.min, layout.max, layout.cols, choose]);

  const [sets, setSets] = useState<Partial<Record<Category, Filters>>>(() => {
    try {
      const stored = JSON.parse(localStorage.getItem("goplex:filters") || "{}");
      return Object.fromEntries(Object.entries(stored).map(([key, value]) => {
        const clean = { ...emptyFilters };
        for (const [field, initial] of Object.entries(emptyFilters)) {
          const v = (value as Record<string,unknown>)?.[field];
          if (typeof v === typeof initial) Object.assign(clean, { [field]: v });
        }
        return [key, clean];
      }));
    } catch { return {}; }
  });
  const filters = sets[category] || emptyFilters;
  const update = (patch: Partial<Filters>) => {
    const next = { ...sets, [category]: { ...filters, ...patch } };
    setSets(next);
    try { localStorage.setItem("goplex:filters", JSON.stringify(next)); } catch { /* Session only. */ }
  };
  return { layout, preference, choose, setWidth, filters, update };
}

export function PosterSize({ view }: { view: ReturnType<typeof useBrowseControls> }) {
  const { min, max, cols } = view.layout;
  return (
    <div className="mt-3 border-t border-white/10 pt-3">
      <div className="mb-1 flex items-center justify-between text-xs font-medium">
        Poster size <span className="text-white/60">{cols} per row</span>
      </div>
      <div className="flex items-center gap-3 text-xs text-white/60">
        Small
        <input type="range" className="min-w-0 flex-1 accent-accent [color-scheme:dark]" aria-label="Poster size"
          aria-valuetext={`${cols} per row`} min={0} max={max-min} value={max-cols} disabled={min === max}
          onChange={(e) => view.choose(max - e.currentTarget.valueAsNumber)} />
        Large
      </div>
    </div>
  );
}

export function BrowseFilters({ filters, change, choices, tv }: {
  filters: Filters; change: (patch: Partial<Filters>) => void; choices: BrowseChoices; tv: boolean;
}) {
  function field(key: keyof Filters, label: string, values: (number|string)[], name: (v: number | string) => string = String) {
    const value = filters[key];
    const options = [emptyFilters[key], ...values];
    if (!options.includes(value)) options.push(value);
    return (
      <div className="min-w-0">
        <div className="mb-1 text-xs text-white/65">{label}</div>
        <Select aria-label={label} value={value} onChange={(v) => change({ [key]: v })}
          className="w-full bg-white/5 px-2.5 py-1.5 text-sm"
          options={options.map((v) => ({ value: v, label: v ? name(v) : "All" }))} />
      </div>
    );
  }
  return (
    <div className="grid grid-cols-2 gap-3">
      {field("watch", "Watch status", Object.keys(watchLabels), (v) => watchLabels[v])}
      {field("server", "Source", choices.servers)}
      {field("addedDays", "Added", [7,30,90], (n) => `Last ${n} days`)}
      {field("year", "Year", choices.years)}
      {!tv && field("genre", "Genre", choices.genres)}
      {!tv && field("minRating", "Rating", [5,6,7,8,9], (n) => `${n}+ stars`)}
      {!tv && field("language", "Audio language", choices.languages, (tag) => languageName(String(tag)))}
    </div>
  );
}

export function filterPills(filters: Filters, update: (patch: Partial<Filters>) => void) {
  return (Object.keys(filters) as (keyof Filters)[]).filter((k) => filters[k]).map((key) => {
    const value = filters[key];
    const label = key === "addedDays" ? `Last ${value} days` : key === "watch" ? watchLabels[value]
      : key === "minRating" ? `★ ${value}+` : key === "language" ? languageName(String(value)) : String(value);
    return { label, remove: () => update({ [key]: emptyFilters[key] }) };
  });
}

export function Pills({ pills, clear }: { pills: ReturnType<typeof filterPills>; clear: () => void }) {
  return (
    <div className="flex h-9 items-start gap-1.5">
      {pills.map(({ label, remove }, index) => (
        <button key={index} aria-label={`Remove ${label} filter`} title={label} onClick={remove}
          className="flex h-7 min-w-0 items-center gap-1 rounded-full bg-accent/15 pl-3 pr-2 text-xs text-accent-soft ring-1 ring-inset ring-accent/25 hover:bg-accent/25">
          <span className="truncate">{label}</span><CloseIcon width={12} height={12} className="shrink-0" />
        </button>
      ))}
      {pills.length > 1 && <button className="h-7 shrink-0 px-1 text-xs text-white/70" onClick={clear}>Clear all</button>}
    </div>
  );
}
