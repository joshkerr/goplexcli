import { PlayIcon } from "./icons";

export interface Toast {
  id: number;
  message: string;
  kind: "info" | "error";
  // Toasts sharing a tag update in place instead of stacking, so a long-running
  // flow (library sync) can live-update a single toast.
  tag?: string;
  // Present on playback feedback, which is drawn as a large box in the middle
  // of the window under this headline instead of in the corner stack.
  headline?: string;
  // Still in progress: the centred box shows a spinner.
  busy?: boolean;
}

// How a toast is shown, beyond its message and kind.
export interface ToastOptions {
  tag?: string;
  // Stay until dismissed or replaced, instead of timing out.
  sticky?: boolean;
  headline?: string;
  busy?: boolean;
}

export type ToastFn = (
  message: string,
  kind?: "info" | "error",
  opts?: ToastOptions
) => void;

// The one centred box a playback's stages share, so "Preparing" turns into
// "Now playing" or the failure rather than stacking under it.
export const PLAYBACK_TAG = "playback";

// For a play that failed: replaces the preparing box, which never times out.
export const PLAYBACK_FAILED: ToastOptions = {
  tag: PLAYBACK_TAG,
  headline: "Playback failed",
};

interface Props {
  toasts: Toast[];
  onDismiss: (id: number) => void;
}

export function Toasts({ toasts, onDismiss }: Props) {
  const corner = toasts.filter((t) => !t.headline);
  const centred = toasts.filter((t) => t.headline);
  return (
    <>
      <div className="pointer-events-none fixed bottom-5 right-5 z-[60] flex w-80 flex-col gap-2">
        {corner.map((t) => (
          <div
            key={t.id}
            onClick={() => onDismiss(t.id)}
            className={`pointer-events-auto animate-fade-in cursor-pointer rounded-xl border px-4 py-3 text-sm shadow-card backdrop-blur ${
              t.kind === "error"
                ? "border-red-500/30 bg-red-950/80 text-red-200"
                : "border-white/10 bg-ink-700/90 text-white/90"
            }`}
          >
            {t.message}
          </div>
        ))}
      </div>

      {/* Centred by the wrapper, not by translating the boxes: animate-fade-in
          animates transform and would undo it. Nothing behind is blocked. */}
      <div className="pointer-events-none fixed inset-0 z-[65] flex flex-col items-center justify-center gap-4 p-6">
        {centred.map((t) => (
          <PlaybackToast key={t.id} toast={t} onDismiss={() => onDismiss(t.id)} />
        ))}
      </div>
    </>
  );
}

function PlaybackToast({ toast, onDismiss }: { toast: Toast; onDismiss: () => void }) {
  const error = toast.kind === "error";
  return (
    <div
      role={error ? "alert" : "status"}
      onClick={onDismiss}
      className={`pointer-events-auto flex w-full max-w-lg animate-fade-in cursor-pointer items-center gap-5 rounded-2xl border-2 px-7 py-6 shadow-[0_24px_70px_-10px_rgba(0,0,0,0.9)] ${
        error ? "border-red-500/70 bg-red-950" : "border-accent/70 bg-ink-700"
      }`}
    >
      <span
        className={`flex h-14 w-14 shrink-0 items-center justify-center rounded-full ${
          error ? "bg-red-500/20 text-red-300" : "bg-accent/15 text-accent"
        }`}
        aria-hidden
      >
        {error ? (
          <span className="text-3xl font-bold leading-none">!</span>
        ) : toast.busy ? (
          <span className="h-8 w-8 animate-spin rounded-full border-4 border-white/15 border-t-accent" />
        ) : (
          <PlayIcon width={28} height={28} />
        )}
      </span>
      <div className="min-w-0">
        <div className={`text-2xl font-bold ${error ? "text-red-100" : "text-white"}`}>
          {toast.headline}
        </div>
        <div
          className={`mt-1 break-words text-base ${
            error ? "line-clamp-6 text-red-200" : "line-clamp-2 text-white/75"
          }`}
        >
          {toast.message}
        </div>
      </div>
    </div>
  );
}
