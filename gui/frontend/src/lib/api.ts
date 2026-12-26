// Thin typed wrapper around the Wails-injected bindings. At runtime Wails
// exposes bound Go methods on window.go.main.App and an event API on
// window.runtime, so we call those directly rather than depending on generated
// binding files. This keeps the frontend buildable on its own (vite build).

import type {
  AppConfig,
  BrowseChoices,
  BrowseOptions,
  Category,
  DownloadConflict,
  DownloadProgress,
  HeroEnrichment,
  HeroSlideItem,
  LibraryInfo,
  MatchCandidate,
  MatchResult,
  Media,
  MediaCard,
  OnExisting,
  Person,
  RemoteServer,
  RemoteTest,
  ScreenChoice,
  Season,
  Server,
  ServerSelection,
  Status,
  UpdateInfo,
} from "./types";

export interface SubtitleMatch {
  fileId: number;
  language: string;
  release: string;
  downloads: number;
  sdh: boolean;
}

type WailsApp = {
  SubtitleStatus(key: string): Promise<{configured: boolean; wyzie: boolean; signedIn: boolean; choice: SubtitleMatch}>;
  SaveWyzieKey(key: string): Promise<void>;
  SubtitleLogin(username: string, password: string): Promise<void>;
  SaveSubtitleKey(key: string): Promise<void>;
  SearchSubtitles(key: string, query: string, languages: string, wyzie: boolean): Promise<SubtitleMatch[]>;
  SelectSubtitle(key: string, match: SubtitleMatch): Promise<void>;
  GetStatus(): Promise<Status>;
  Login(username: string, password: string): Promise<Server[]>;
  SaveServers(selections: ServerSelection[]): Promise<void>;
  GetConfig(): Promise<AppConfig>;
  SaveConfig(cfg: AppConfig): Promise<void>;
  Screens(): Promise<ScreenChoice[] | null>;
  Reindex(): Promise<void>;
  Update(): Promise<void>;
  ListCategory(category: string, opts: BrowseOptions): Promise<MediaCard[]>;
  BrowseChoices(): Promise<Omit<BrowseChoices, "genres">>;
  MovieGenres(): Promise<string[]>;
  WarmPosters(urls: string[]): Promise<void>;
  SyncFromLAN(): Promise<void>;
  AppVersion(): Promise<string>;
  CheckUpdate(): Promise<UpdateInfo>;
  ApplyUpdate(): Promise<void>;
  Search(query: string): Promise<MediaCard[]>;
  SearchPeople(query: string): Promise<Person[] | null>;
  SimilarItems(key: string): Promise<MediaCard[] | null>;
  GetItem(key: string): Promise<Media>;
  GetSeasons(showTitle: string): Promise<Season[]>;
  GetEpisodes(showTitle: string, season: number): Promise<Media[]>;
  Play(keys: string[], resume: boolean): Promise<void>;
  Download(
    keys: string[],
    destOverride: string,
    onExisting: OnExisting
  ): Promise<void>;
  CheckDownloadConflicts(
    keys: string[],
    destOverride: string
  ): Promise<DownloadConflict[] | null>;
  ToggleFavorite(key: string): Promise<boolean>;
  ListFavoriteKeys(): Promise<string[] | null>;
  ListDownloads(): Promise<DownloadProgress[] | null>;
  CancelDownload(id: string): Promise<void>;
  SendToRclonecp(id: string): Promise<void>;
  PauseDownload(id: string): Promise<void>;
  ResumeDownload(id: string): Promise<void>;
  ClearDownloadHistory(): Promise<void>;
  ListRemoteServers(): Promise<RemoteServer[] | null>;
  SaveRemoteServers(servers: RemoteServer[]): Promise<void>;
  TestRemoteServer(
    url: string,
    fallbackUrl: string,
    token: string
  ): Promise<RemoteTest>;
  DownloadRemote(
    keys: string[],
    server: string,
    onExisting: OnExisting
  ): Promise<void>;
  ListRemoteDownloads(): Promise<DownloadProgress[] | null>;
  CancelRemoteDownload(id: string): Promise<void>;
  ClearRemoteDownloadHistory(): Promise<void>;
  GetLibraryInfo(): Promise<LibraryInfo>;
  PickLibraryFolder(): Promise<string>;
  AddLibrary(
    path: string,
    type: string,
    name: string,
    remote: string
  ): Promise<void>;
  RemoveLibrary(name: string): Promise<void>;
  SetLibraryEnabled(name: string, enabled: boolean): Promise<void>;
  SearchMatches(
    key: string,
    kind: string,
    query: string,
    year: number
  ): Promise<MatchCandidate[] | null>;
  ApplyMatch(key: string, tmdbID: number): Promise<MatchResult>;
  GetHeroSlides(category: string): Promise<HeroSlideItem[] | null>;
  GetHeroEnrichment(key: string): Promise<HeroEnrichment>;
  OpenExternalURL(rawURL: string): Promise<void>;
};

type WailsRuntime = {
  EventsOn(event: string, cb: (data: any) => void): () => void;
  EventsOff(event: string): void;
};

declare global {
  interface Window {
    go?: { main?: { App?: WailsApp } };
    runtime?: WailsRuntime;
  }
}

/**
 * True when running on macOS. The GUI only ever runs inside the Wails webview
 * (WKWebView on macOS, WebView2 on Windows), so the user-agent platform string
 * is a reliable signal. Used to reserve space for the inset traffic-light
 * window controls, which overlay the top-left of the content.
 */
export const isMac =
  typeof navigator !== "undefined" &&
  /Mac|iPhone|iPad|iPod/.test(navigator.platform || navigator.userAgent);

function app(): WailsApp {
  const a = window.go?.main?.App;
  if (!a) {
    throw new Error(
      "Wails bindings unavailable - run the app via `wails dev` or a built binary."
    );
  }
  return a;
}

// In development mode Vite may render React just before Wails has injected its
// bindings into the webview. Wait briefly instead of turning that harmless
// startup race into a permanent loading screen.
async function waitForApp(timeoutMs = 5000): Promise<WailsApp> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const bound = window.go?.main?.App;
    if (bound) return bound;
    await new Promise((resolve) => window.setTimeout(resolve, 50));
  }
  return app(); // Throw the existing actionable error after the timeout.
}

export const api = {
  subtitleStatus: (key: string) => app().SubtitleStatus(key),
  saveWyzieKey: (key: string) => app().SaveWyzieKey(key),
  subtitleLogin: (username: string, password: string) => app().SubtitleLogin(username, password),
  saveSubtitleKey: (key: string) => app().SaveSubtitleKey(key),
  searchSubtitles: (key: string, query: string, languages: string, wyzie: boolean) =>
    app().SearchSubtitles(key, query, languages, wyzie),
  selectSubtitle: (key: string, match: SubtitleMatch) => app().SelectSubtitle(key, match),
  getStatus: async () => (await waitForApp()).GetStatus(),
  login: (u: string, p: string) => app().Login(u, p),
  saveServers: (s: ServerSelection[]) => app().SaveServers(s),
  getConfig: () => app().GetConfig(),
  saveConfig: (c: AppConfig) => app().SaveConfig(c),
  screens: async () => (await (await waitForApp()).Screens()) ?? [],
  reindex: () => app().Reindex(),
  update: () => app().Update(),
  listCategory: (c: Category, opts: BrowseOptions) =>
    app().ListCategory(c, opts),
  browseChoices: () => app().BrowseChoices(),
  movieGenres: () => app().MovieGenres(),
  warmPosters: (urls: string[]) => app().WarmPosters(urls),
  syncFromLAN: () => app().SyncFromLAN(),
  appVersion: () => app().AppVersion(),
  checkUpdate: () => app().CheckUpdate(),
  applyUpdate: () => app().ApplyUpdate(),
  search: (q: string) => app().Search(q),
  searchPeople: async (q: string) => (await app().SearchPeople(q)) ?? [],
  similarItems: async (key: string) => (await app().SimilarItems(key)) ?? [],
  getItem: (key: string) => app().GetItem(key),
  getSeasons: (show: string) => app().GetSeasons(show),
  getEpisodes: (show: string, season: number) =>
    app().GetEpisodes(show, season),
  play: (keys: string[], resume: boolean) => app().Play(keys, resume),
  download: (keys: string[], dest: string, onExisting: OnExisting = "") =>
    app().Download(keys, dest, onExisting),
  checkDownloadConflicts: async (keys: string[], dest: string) =>
    (await app().CheckDownloadConflicts(keys, dest)) ?? [],
  toggleFavorite: (key: string) => app().ToggleFavorite(key),
  listFavoriteKeys: async () => (await app().ListFavoriteKeys()) ?? [],
  listDownloads: async () => (await app().ListDownloads()) ?? [],
  cancelDownload: (id: string) => app().CancelDownload(id),
  sendToRclonecp: (id: string) => app().SendToRclonecp(id),
  pauseDownload: (id: string) => app().PauseDownload(id),
  resumeDownload: (id: string) => app().ResumeDownload(id),
  clearDownloadHistory: () => app().ClearDownloadHistory(),
  listRemoteServers: async () => (await app().ListRemoteServers()) ?? [],
  saveRemoteServers: (servers: RemoteServer[]) =>
    app().SaveRemoteServers(servers),
  testRemoteServer: (url: string, fallbackUrl: string, token: string) =>
    app().TestRemoteServer(url, fallbackUrl, token),
  downloadRemote: (keys: string[], server: string, onExisting: OnExisting = "") =>
    app().DownloadRemote(keys, server, onExisting).then((result) => {
      window.dispatchEvent(new Event("remote-download-started"));
      return result;
    }),
  listRemoteDownloads: async () => (await app().ListRemoteDownloads()) ?? [],
  cancelRemoteDownload: (id: string) => app().CancelRemoteDownload(id),
  clearRemoteDownloadHistory: () => app().ClearRemoteDownloadHistory(),
  getLibraryInfo: () => app().GetLibraryInfo(),
  // Native folder picker; resolves to "" when cancelled.
  pickLibraryFolder: () => app().PickLibraryFolder(),
  addLibrary: (
    path: string,
    type: "movie" | "show",
    name: string,
    remote: string
  ) => app().AddLibrary(path, type, name, remote),
  removeLibrary: (name: string) => app().RemoveLibrary(name),
  setLibraryEnabled: (name: string, enabled: boolean) =>
    app().SetLibraryEnabled(name, enabled),
  // TMDB candidates for re-matching a locally indexed title; year 0 = any.
  searchMatches: async (
    key: string,
    kind: "movie" | "tv",
    query: string,
    year: number
  ) => (await app().SearchMatches(key, kind, query, year)) ?? [],
  // tmdbID 0 restores automatic matching.
  applyMatch: (key: string, tmdbID: number) => app().ApplyMatch(key, tmdbID),
  getHeroSlides: async (category: Category) =>
    (await app().GetHeroSlides(category)) ?? [],
  getHeroEnrichment: (key: string) => app().GetHeroEnrichment(key),
  openExternalURL: (rawURL: string) => app().OpenExternalURL(rawURL),
};

/** Subscribe to a backend event. Returns an unsubscribe function. */
export function onEvent<T = any>(
  event: string,
  cb: (data: T) => void
): () => void {
  const rt = window.runtime;
  if (!rt) return () => {};
  return rt.EventsOn(event, cb);
}
