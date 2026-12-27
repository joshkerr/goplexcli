// Live refresh beam + frosted floating status pill + one-shot settle sheen
// shown over the library grid while a sync/update/reindex runs and lands.
import type { SyncCardState } from "./SyncCard";

export function RefreshBeam({ active }: { active: boolean }) {
  if (!active) return null;
  return (
    <div className="refresh-beam" aria-hidden="true">
      <div className="refresh-beam-comet" />
    </div>
  );
}

export function RefreshPill({ card }: { card: SyncCardState | null }) {
  if (!card || card.phase === "failed") return null;
  const running = card.phase === "running";
  const p = card.progress;
  const sized = running && !!p && p.total > 0;
  const pct = sized ? Math.floor(Math.max(0, Math.min(100, (p!.items / p!.total) * 100))) : null;
  const label = running
    ? pct !== null
      ? `Updating library · ${pct}%`
      : card.message || "Updating library…"
    : card.message || "Library updated";

  return (
    <div className="refresh-pill-host" role="status" aria-live="polite">
      <div className={`refresh-pill ${running ? "is-updating" : "is-done"}`}>
        {running ? (
          <span className="refresh-orbit" aria-hidden="true">
            <span className="refresh-orbit-ring" />
            <span className="refresh-orbit-core" />
          </span>
        ) : (
          <svg
            className="refresh-check"
            width="15"
            height="15"
            viewBox="0 0 20 20"
            fill="currentColor"
            aria-hidden="true"
          >
            <path
              fillRule="evenodd"
              d="M10 18a8 8 0 1 0 0-16 8 8 0 0 0 0 16Zm3.86-9.81a.75.75 0 0 0-1.22-.88l-3.48 4.79-1.88-1.88a.75.75 0 1 0-1.06 1.06l2.5 2.5a.75.75 0 0 0 1.14-.09l4-5.5Z"
              clipRule="evenodd"
            />
          </svg>
        )}
        <span className="max-w-[340px] truncate">{label}</span>
      </div>
    </div>
  );
}

export function RefreshSettleSheen({ settleKey }: { settleKey: number }) {
  if (settleKey <= 0) return null;
  return <div key={settleKey} className="refresh-settle-sheen" aria-hidden="true" />;
}
