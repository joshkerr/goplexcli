import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { api, type SubtitleMatch } from "../lib/api";
import type { Media } from "../lib/types";
import { CloseIcon } from "./icons";

const automatic: SubtitleMatch = { fileId: 0, language: "", release: "", downloads: 0, sdh: false };
const input = "min-w-0 rounded-lg bg-ink-900 px-3 py-2 text-sm text-white ring-1 ring-white/15 focus:ring-accent";
const label = (m: SubtitleMatch) => m.language.toUpperCase() + " · " + (m.release || "Subtitle " + m.fileId);

export function SubtitleButton({ item, compact }: { item: Media; compact?: boolean }) {
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState<SubtitleMatch>(automatic);

  // Don't issue one bridge call per episode as a season opens.
  useEffect(() => {
    if (compact || open) return;
    let live = true;
    api.subtitleStatus(item.key).then(s => { if (live) setSelected(s.choice); }).catch(() => {});
    return () => { live = false; };
  }, [compact, open, item.key]);

  return <>
    <button type="button" onClick={() => setOpen(true)}
      aria-label={"Subtitles for " + item.displayTitle}
      title={selected.fileId ? label(selected) : "Choose subtitles"}
      className={compact
        ? "mt-3 shrink-0 rounded-lg p-2 text-white/60 hover:bg-white/10 hover:text-accent"
        : "flex w-full min-w-0 items-center gap-2 rounded-xl bg-white/5 px-3 py-2.5 text-left text-sm hover:bg-white/10"}>
      <svg width="19" height="19" viewBox="0 0 24 24" className={"shrink-0 " + (selected.fileId ? "text-accent" : "")}
        aria-hidden fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
        <rect x="2" y="4" width="20" height="16" rx="4"/>
        <path d="M6 12h4m4 0h4M6 16h1m4 0h7"/>
      </svg>
      {!compact && <><span>Subtitles</span>
        <span className="ml-auto truncate text-xs text-white/60">{selected.fileId ? label(selected) : "Automatic"}</span>
      </>}
    </button>
    {open && createPortal(<Picker item={item} onClose={() => setOpen(false)}
      onChoose={match => { setSelected(match); setOpen(false); }}/>, document.body)}
  </>;
}

function Picker({ item, onClose, onChoose }: {
  item: Media; onClose: () => void; onChoose: (choice: SubtitleMatch) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [query, setQuery] = useState(item.type === "episode" ? item.parentTitle : item.title);
  const [languages, setLanguages] = useState(() => localStorage.getItem("goplex:subLanguages") || "en");
  const [key, setKey] = useState("");
  const [wyzie, setWyzie] = useState(false);
  const [signedIn, setSignedIn] = useState(false);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [editing, setEditing] = useState(false);
  const [choice, setChoice] = useState(automatic);
  const [matches, setMatches] = useState<SubtitleMatch[]>([]);
  const [busy, setBusy] = useState("Loading…");
  const [message, setMessage] = useState("");

  async function changeProvider(useWyzie: boolean) {
    setBusy("Loading…");
    setWyzie(useWyzie);
    setKey("");
    setPassword("");
    setMessage("");
    setMatches([]);
    try {
      const status = await api.subtitleStatus(item.key);
      setSignedIn(status.signedIn);
      const configured = useWyzie ? status.wyzie : status.configured;
      setEditing(!configured);
      if (configured) await search(useWyzie, false);
      else setBusy("");
    } catch (err) { setMessage(String(err)); setBusy(""); }
  }

  async function login() {
    setBusy(signedIn ? "Signing out…" : "Signing in…");
    try {
      await api.subtitleLogin(signedIn ? "" : username, signedIn ? "" : password);
      setSignedIn(!signedIn);
      setMessage(signedIn ? "Signed out." : "Signed in to OpenSubtitles.");
    } catch (err) { setMessage(String(err)); }
    finally { setPassword(""); setBusy(""); }
  }

  async function search(useWyzie = wyzie, save = editing) {
    setBusy("Finding subtitles…");
    setMatches([]);
    setMessage("");
    try {
      if (save) {
        await (useWyzie ? api.saveWyzieKey : api.saveSubtitleKey)(key);
        setKey("");
        setEditing(false);
      }
      const results = await api.searchSubtitles(item.key, query, languages, useWyzie);
      localStorage.setItem("goplex:subLanguages", languages);
      setMatches(results);
      if (!results.length) setMessage("No matches. Try another title or language code.");
    } catch (err) { setMessage(String(err)); }
    finally { setBusy(""); }
  }

  useEffect(() => {
    let live = true;
    const node = dialog.current!;
    node.showModal();
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopImmediatePropagation();
      onClose();
    };
    window.addEventListener("keydown", escape, true);
    api.subtitleStatus(item.key).then(s => {
      if (!live) return;
      setChoice(s.choice);
      setWyzie(s.wyzie);
      setSignedIn(s.signedIn);
      if (s.wyzie || s.configured) void search(s.wyzie, false);
      else { setEditing(true); setBusy(""); }
    }).catch(err => { setMessage(String(err)); setBusy(""); });
    return () => {
      live = false;
      window.removeEventListener("keydown", escape, true);
      node.close();
    };
  }, [item.key]);

  async function choose(match: SubtitleMatch) {
    setBusy("Saving selection…");
    setMessage("");
    try {
      await api.selectSubtitle(item.key, match);
      onChoose(match);
    } catch (err) { setMessage(String(err)); }
    finally { setBusy(""); }
  }

  return <dialog ref={dialog} aria-label="Subtitles" className="m-auto w-[min(34rem,92vw)] rounded-2xl bg-ink-800 p-0 text-white shadow-2xl backdrop:bg-black/70">
    <div className="flex max-h-[80vh] flex-col gap-4 p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-lg font-semibold">Subtitles</h2>
          <p className="truncate text-sm text-white/60">{item.displayTitle}</p>
        </div>
        <button type="button" className="rounded-lg p-2 hover:bg-white/10" onClick={onClose} aria-label="Close subtitles">
          <CloseIcon width={16} height={16} />
        </button>
      </div>
      {choice.fileId !== 0 && <div className="flex items-center gap-3 rounded-lg bg-white/5 p-3 text-xs">
        <span className="truncate text-accent">{label(choice)}</span>
        <button className="ml-auto shrink-0 hover:underline" disabled={!!busy} onClick={() => choose(automatic)}>Use automatic</button>
      </div>}
      <form className="space-y-3" onSubmit={e => { e.preventDefault(); void search(); }}>
        <div className="flex items-center justify-between text-xs text-white/60">
          <select className={input} aria-label="Subtitle provider" value={wyzie ? "Wyzie" : "OpenSubtitles"}
            disabled={!!busy} onChange={e => void changeProvider(e.target.value === "Wyzie")}>
            <option>Wyzie</option><option>OpenSubtitles</option>
          </select>
          {!editing && <button type="button" disabled={!!busy} onClick={() => setEditing(true)}>Change API key</button>}
        </div>
        {editing && <input className={input+" w-full"} type="password" placeholder={wyzie ? "Wyzie API key" : "OpenSubtitles API key"} aria-label="Provider API key"
          required autoComplete="off" value={key} onChange={e => setKey(e.target.value)} />}
        <fieldset disabled={!!busy} className="flex gap-2">
          <input required className={input+" flex-1"} aria-label="Movie or show" value={query} onChange={e => setQuery(e.target.value)} />
          <input required className={input+" w-20"} aria-label="Language codes" placeholder="en, fr" value={languages} onChange={e => setLanguages(e.target.value)} />
          <button className="rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-ink-900 disabled:opacity-60">{editing ? "Save & search" : "Search"}</button>
        </fieldset>
      </form>
      {!wyzie && !editing && <details className="text-xs text-white/70">
        <summary className="cursor-pointer">{signedIn ? "OpenSubtitles account" : "Sign in to OpenSubtitles"}</summary>
        <form className="mt-2 flex gap-2" onSubmit={e => { e.preventDefault(); void login(); }}>
          {!signedIn && <>
            <input required className={input+" flex-1"} placeholder="Username" aria-label="Username" value={username} onChange={e => setUsername(e.target.value)} />
            <input required type="password" className={input+" flex-1"} placeholder="Password" aria-label="Password" value={password} onChange={e => setPassword(e.target.value)} />
          </>}
          <button className="text-accent" disabled={!!busy}>{signedIn ? "Sign out" : "Sign in"}</button>
        </form>
      </details>}
      <p role="status" className="text-xs text-white/60">{busy || message || "Pick a release to use when you play this title."}</p>
      {matches.length > 0 && <div className="min-h-0 overflow-y-auto">
        {matches.map(m => <button key={m.fileId} type="button" disabled={!!busy} onClick={() => choose(m)}
          className="block w-full rounded-lg px-3 py-2 text-left hover:bg-white/10 focus:bg-white/10 disabled:opacity-60">
          <span className="block break-words text-sm">{label(m)}</span>
          <span className="text-xs text-white/50">{m.downloads.toLocaleString()} downloads{m.sdh ? " · SDH" : ""}{m.fileId === choice.fileId ? " · Selected" : ""}</span>
        </button>)}
      </div>}
    </div>
  </dialog>;
}
