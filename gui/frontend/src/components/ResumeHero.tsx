import { useEffect, useState } from "react";
import { api } from "../lib/api";
import type { Media, MediaCard } from "../lib/types";
import { PlayIcon } from "./icons";

export function ResumeHero({ card, onSelect, onError }: {
  card: MediaCard;
  onSelect: (card: MediaCard) => void;
  onError: (message: string) => void;
}) {
  const [detail, setDetail] = useState<Media>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let stale = false;
    api.getItem(card.key).then((item) => { if (!stale) setDetail(item); }).catch(() => {});
    return () => { stale = true; };
  }, [card.key]);
  const resume = async () => {
    setBusy(true);
    try { await api.play([card.key], true); }
    catch (e) { onError(String(e)); }
    finally { setBusy(false); }
  };
  const left = detail && Math.ceil((detail.duration - detail.viewOffset) / 60000);
  const episode = card.type === "episode" && detail?.parentTitle;
  return (
    <section className="resume-hero relative mx-8 flex h-[292px] items-center overflow-hidden rounded-3xl bg-ink-700">
      {(detail?.artURL || card.thumbURL) && (
        <img alt="" className={detail?.artURL ? "absolute inset-0 h-full w-full object-cover" : "absolute right-0 h-full w-1/2 object-cover object-top"}
          src={detail?.artURL || detail?.thumbURL || card.thumbURL} />
      )}
      <div className="relative z-10 w-3/4 px-8">
        <div className="text-xs font-semibold uppercase tracking-[.17em] text-accent-soft">Up next</div>
        <h2 className="mt-2 line-clamp-2 text-4xl font-bold tracking-tight">{episode || card.title}</h2>
        <div className="mt-2 truncate text-sm text-white/80">
          {episode && `S${detail.parentIndex} E${detail.index} · ${card.title} · `}
          {left && left > 0 ? `${left} min left` : `${card.progressPct}% watched`}
        </div>
        <div className="mt-3 h-1 max-w-xs overflow-hidden rounded-full bg-white/20">
          <div className="h-full bg-accent" style={{ width: card.progressPct + "%" }} />
        </div>
        <div className="mt-5 flex gap-2 text-sm font-semibold">
          <button className="flex items-center gap-1 rounded-full bg-accent px-5 py-2 text-ink-900 hover:bg-accent-soft" disabled={busy} onClick={resume}>
            <PlayIcon width={16} height={16} /> Resume
          </button>
          <button className="glass-control px-5 py-2" onClick={() => onSelect(card)}>Details</button>
        </div>
      </div>
    </section>
  );
}
