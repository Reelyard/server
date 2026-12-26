// Thin client for Reelyard's /api/v1.

export type User = { id: number; username: string; createdAt: string };
export type APIKey = { id: number; name: string; prefix: string; createdAt: string; lastUsedAt?: string };
export type Device = {
  id: number;
  name: string;
  platform?: string;
  createdAt: string;
  approvedAt?: string;
  lastUsedAt?: string;
  lastIp?: string;
  paired: boolean;
  viewerId: number | null;
};
export type SystemInfo = {
  version: string;
  commit: string;
  buildDate: string;
  goVersion: string;
  os: string;
  arch: string;
  dataDir: string;
  downloadDir: string;
  libraryDir: string;
  configFile: string;
  schema: number;
  uptimeSec: number;
};

export type Supplier = {
  id: number;
  name: string;
  manifestUrl: string;
  displayUrl: string;
  addonId: string;
  version: string;
  description?: string;
  logo?: string;
  resources: string[];
  types: string[];
  configurable: boolean;
  enabled: boolean;
  priority: number;
  language: string;
  lastCheckedAt?: string;
  lastOkAt?: string;
  lastError?: string;
};
export type CatalogAddon = {
  name: string;
  description?: string;
  logo?: string;
  version: string;
  manifestUrl: string;
  configureUrl?: string;
  resources: string[];
  types: string[];
  official: boolean;
  configurable: boolean;
  configurationRequired: boolean;
  installed: boolean;
};
export type SupplierCheck = { resource: string; type: string; title: string; count: number; usable: number; samples?: string[]; error?: string; durationMs: number };
export type SupplierTest = { ok: boolean; message: string; checks: SupplierCheck[] };

export type MetaResult = { id: string; type: "movie" | "series"; name: string; year?: string; poster?: string };
export type Video = { id: string; title?: string; season: number; episode: number; released: string; overview?: string; thumbnail?: string };
export type Meta = {
  id: string;
  type: "movie" | "series";
  name: string;
  year?: string;
  releaseInfo?: string;
  description?: string;
  poster?: string;
  background?: string;
  runtime?: string;
  genres?: string[];
  imdbRating?: string;
  status?: string;
  videos?: Video[];
};

export type ReleaseInfo = {
  title: string;
  year?: number;
  seasons?: number[];
  episodes?: number[];
  seasonPack?: boolean;
  complete?: boolean;
  resolution?: string;
  source?: string;
  codec?: string;
  bitDepth?: number;
  hdr?: string[];
  audio?: string[];
  channels?: string;
  languages?: string[];
  multi?: boolean;
  group?: string;
  upscaled?: boolean;
};
export type Candidate = {
  key: string;
  supplierId: number;
  supplierName: string;
  alsoFrom?: string[];
  infoHash?: string;
  fileIdx?: number;
  sources?: string[];
  stream: { torrentName: string; filePath?: string; info: ReleaseInfo; seeders: number; size?: number; site?: string; label?: string };
  usable: boolean;
  problems?: string[];
  langFrom?: string;
  eval?: Evaluation;
};
export type StreamSearch = {
  type: string;
  id: string;
  season?: number;
  episode?: number;
  candidates: Candidate[];
  suppliers: { id: number; name: string; count: number; error?: string; durationMs: number }[];
  profile?: string;
  summary?: string;
};

export type Download = {
  id: number;
  infoHash: string;
  fileIdx: number;
  name: string;
  filePath?: string;
  titleType?: string;
  titleId?: string;
  titleName?: string;
  state: "queued" | "metadata" | "downloading" | "paused" | "seeding" | "failed" | "done";
  error?: string;
  size: number;
  doneBytes: number;
  uploaded: number;
  addedAt: string;
  completedAt?: string;
  importState?: "" | "importing" | "imported" | "failed" | "skipped";
  importError?: string;
  dataRemoved?: boolean;
  progress: number;
  downRate: number;
  upRate: number;
  peers: number;
  seeds: number;
  eta: number;
  ratio: number;
  seeders: number; // the release's seeders when found; -1 = not known
  starved?: boolean; // stopped because nobody was sending it
};
export type DownloadSettings = {
  maxActive: number;
  downloadLimitKBps: number;
  uploadLimitKBps: number;
  seedRatio: number;
  seedHours: number;
  stallMinutes: number;
  minFreeGB: number;
  trackerListOff: boolean;
};
export type TrackerList = { count: number; fetchedAt: string | null; error?: string };
export type NetworkStatus = { interface?: string; address?: string; ok: boolean; message?: string };
export type BlockedRelease = { infoHash: string; fileIdx: number; itemId: string; name: string; reason: string; createdAt: string };
export type NewDownload = {
  infoHash: string;
  fileIdx?: number;
  sources?: string[];
  name: string;
  titleType?: string;
  titleId?: string;
  titleName?: string;
  seeders?: number;
};

export type SubtitleFile = { id: number; mediaFileId: number; lang: string; path: string; source: string; createdAt: string; shiftMs: number };
export type SubTrack = { stream: number; codec: string; lang: string; title?: string; text: boolean; forced?: boolean; hearingImpaired?: boolean };
export type SubtitleOffer = { key: string; supplier: string; sourceId: string; lang: string; inUse: boolean };
export type AudioTrack = { lang: string; default: boolean; codec: string; channels: number; title?: string };
export type AudioJob = { state: "queued" | "copying" | "waiting" | "failed"; percent?: number; error?: string };
export type FileAudio = { file: MediaFile; audio: { tracks: AudioTrack[]; version: string; problem?: string }; job: AudioJob | null };
export type CheckRow = {
  id: number;
  titleType: string;
  titleId: string;
  titleName: string;
  path: string;
  size: number;
  subtitles: string[]; // wanted languages it has none in
  lastSearch?: "none" | "failed";
  audio: string[]; // "" for a track that doesn't name its language
  playFirst?: string;
  noAudio?: string;
  unsure?: boolean;
  shared?: boolean;
  resolution?: string;
  release?: { name: string; size?: number; pack?: boolean; seeders: number; resolution?: string; lower?: boolean };
  releaseNote?: string; // why none was found
  replace?: { state: "queued" | "paused" | "downloading" | "waiting" | "importing" | "failed"; name: string; lang: string; percent?: number; error?: string };
  problem?: string;
  job?: AudioJob;
};
export type SubtitleRun = { running: boolean; done: number; total: number; saved: number; none: number; failed: number; title?: string; error?: string; stopped?: boolean };
export type ReleaseRun = { running: boolean; done: number; total: number; title?: string; error?: string; stopped?: boolean };
// A saved subtitle that isn't as it should be.
export type MatchRow = {
  id: number; // the subtitle's
  fileId: number;
  titleType: string;
  titleId: string;
  titleName: string;
  path: string;
  lang: string;
  source: string;
  state: "move" | "remove" | "retime" | "own" | "short" | "unsure";
  to?: string; // the title id it belongs to
  known?: boolean; // it isn't needed there
};
export type MatchRun = { running: boolean; done: number; total: number; title?: string; error?: string; stopped?: boolean; right: number; blind: number; failed: number; rows: MatchRow[] };
export type LibraryCheck = {
  match: MatchRun;
  releases: ReleaseRun;
  scan: { running: boolean; done: number; total: number };
  files: number;
  rows: CheckRow[];
  subtitles: SubtitleRun;
  canSearch: boolean;
  noAudioLang: number; // files of titles without an audio language
};
export type SubtitleChange = { file: MediaFile; firstLine?: { at: number; text: string } };
export type MediaFile = {
  id: number;
  downloadId?: number;
  titleType: string;
  titleId: string;
  titleName: string;
  path: string;
  size: number;
  method: "hardlink" | "copy" | "remux";
  resolution?: string;
  videoCodec?: string;
  durationSec?: number;
  audioLangs: string[];
  embeddedSubs: string[];
  importedAt: string;
  subtitles: SubtitleFile[];
  subTracks: SubTrack[] | null; // null until checked
};
export type SubtitleResult = { lang: string; status: "embedded" | "present" | "saved" | "none" | "failed"; path?: string; source?: string; error?: string };
export type Activity = { id: number; time: string; level: "info" | "warn" | "error"; kind: string; titleId?: string; message: string };
export type LibrarySettings = { subtitleLangs: string[]; audioFirst: boolean };
export type Language = { code: string; name: string };

export type Profile = {
  id: number;
  name: string;
  resolutions: string[];
  movieMinMB: number;
  movieMaxMB: number;
  episodeMinMB: number;
  episodeMaxMB: number;
  audioLangs: string[];
  audioRequired: boolean;
  subtitleLangs: string[];
  blockedTerms: string[];
  preferredTerms: string[];
  minSeeders: number;
  seedRatio: number;
  seedHours: number;
};
export type Tracked = {
  id: number;
  imdbId: string;
  type: "movie" | "series";
  name: string;
  year?: number;
  poster?: string;
  profileId: number;
  monitor: "all" | "future" | "none";
  seasons: number[];
  addedAt: string;
  refreshedAt?: string;
  wanted: number;
  downloading: number;
  imported: number;
  unaired: number;
};
export type Item = {
  id: number;
  titleId: number;
  itemId: string;
  season: number;
  episode: number;
  name?: string;
  airDate?: string;
  monitored: boolean;
  state: "unaired" | "missing" | "downloading" | "imported";
  downloadId?: number;
  attempts: number;
  nextSearchAt?: string;
  lastSearchAt?: string;
  note?: string;
};
export type Evaluation = { accepted: boolean; score: number; rejections?: string[]; notes?: string[] };

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

export type DlnaSettings = { enabled: boolean; name: string; port: number; interfaces: string[]; transcode: boolean; trackProgress: boolean; watchedMark: boolean; tvs: string[] };
export type DlnaServer = { name: string; port: number; viewerId?: number; running: boolean; error?: string; conflict?: string };
export type DlnaStatus = { running: boolean; addresses: string[]; error?: string; ffmpeg: boolean; ffprobe: boolean; servers: DlnaServer[] };
export type TV = { address: string; name?: string; model: string; lastSeen: string };
export type Viewer = { id: number; name: string; slot: number; allTitles: boolean; titles: string[]; dlna: boolean; tvs: string[]; createdAt: string };
export type ViewerInput = { name: string; allTitles: boolean; titles: string[]; dlna: boolean; tvs: string[] };
export type NetInterface = { name: string; addrs: string[]; virtual: boolean };
export type DlnaState = { settings: DlnaSettings; status: DlnaStatus; interfaces: NetInterface[] };
export type MediaServerKind = "jellyfin" | "emby" | "plex";
export type MediaServer = {
  id: string;
  kind: MediaServerKind;
  name: string;
  url: string;
  hasToken: boolean;
  enabled: boolean;
  lastAt?: string;
  lastError?: string;
};
export type MediaServerInput = { id?: string; kind: MediaServerKind; name: string; url: string; token: string; enabled: boolean };

export type FolderInfo = { path: string; free: number };
export type Onboarding = {
  done: boolean;
  download: FolderInfo;
  library: FolderInfo;
  hardlinks: boolean;
  configFile: string;
  locked: string;
  canRestart: boolean;
  suppliers: number;
};
export type FoldersResult = { changed: boolean; restarting: boolean; hardlinks: boolean; download: FolderInfo; library: FolderInfo };

// ImportResult says what a settings import changed.
export type ImportCount = { added: number; updated: number; skipped: number };
export type ImportResult = {
  settings: string[];
  suppliers: ImportCount;
  profiles: ImportCount;
  mediaServers: ImportCount;
  viewers: ImportCount;
  titles: ImportCount;
  problems: string[];
  sections: Record<string, number>;
};

// UpdateStatus is the current version, the latest release and what can be done.
export type UpdateSettings = { channel: "stable" | "beta"; auto: boolean };
export type Release = { version: string; name: string; url: string; notes: string; publishedAt: string; prerelease: boolean };
export type UpdateStatus = {
  current: string;
  dev: boolean;
  method: "binary" | "docker" | "package" | "homebrew" | "dev";
  canApply: boolean;
  reason?: string;
  instructions?: string;
  settings: UpdateSettings;
  latest: Release | null;
  available: boolean;
  checkedAt: string | null;
  checkError?: string;
  state: "idle" | "updating" | "restarting" | "failed";
  stateError?: string;
};

// BrowseCatalog is a supplier catalog Reelyard can show (Trending, Popular…).
export type BrowseCatalog = { supplierId: number; supplier: string; type: "movie" | "series"; id: string; name: string; genres: string[]; genreRequired: boolean };
export type BrowseItem = { id: string; type: string; name: string; poster?: string; releaseInfo?: string; imdbRating?: string };

// AddonLink is one person's Nuvio/Stremio install link; url is "" when they have none.
export type AddonLink = { userId: number; name: string; viewer: boolean; url: string };

export type MusicAlbum = {
  id: number;
  dir: string;
  artist: string;
  title: string;
  year?: number;
  cover?: string;
  addedAt: string;
  tracks: number;
  durationSec: number;
  size: number;
};
export type MusicTrack = {
  id: number;
  title: string;
  artist: string;
  disc?: number;
  track?: number;
  durationSec: number;
  codec: string;
  bitrate?: number;
  sampleRate?: number;
  bitDepth?: number;
};
export type MusicProblem = {
  folder: string;
  files: number;
  reason: string;
  needsNames?: boolean;
  guess: { artist: string; album: string; year: number };
};
export type MusicSettings = { lookup: boolean };
export type MusicStatus = {
  importDir: string;
  musicDir: string;
  tools: boolean;
  busy: "" | "scanning" | "importing";
  waiting: number;
  problems: MusicProblem[];
  settings: MusicSettings;
  fetches: MusicFetch[];
};
export type ArchiveAlbum = {
  id: string;
  artist: string;
  title: string;
  date?: string;
  kind: "concert" | "netlabel" | "record";
  formats: ("flac" | "mp3")[];
  url: string;
};
export type MusicFetch = {
  id: string;
  format: "flac" | "mp3";
  artist: string;
  title: string;
  state: "waiting" | "downloading" | "failed";
  error?: string;
  size: number;
  done: number;
};

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const raw = body instanceof Blob;
  const res = await fetch("/api/v1" + path, {
    method,
    credentials: "same-origin",
    headers: body !== undefined && !raw ? { "Content-Type": "application/json" } : undefined,
    body: raw ? body : body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    /* empty or non-JSON body */
  }
  if (!res.ok) {
    const msg = (data as { error?: string } | null)?.error ?? `Request failed (${res.status})`;
    if (res.status === 401) window.dispatchEvent(new Event("reelyard:signed-out"));
    throw new ApiError(res.status, msg);
  }
  return data as T;
}

export const api = {
  setupNeeded: () => request<{ needed: boolean }>("GET", "/setup").then((r) => r.needed),
  setup: (username: string, password: string) =>
    request<{ user: User }>("POST", "/setup", { username, password }).then((r) => r.user),
  login: (username: string, password: string) =>
    request<{ user: User }>("POST", "/auth/login", { username, password }).then((r) => r.user),
  logout: () => request<void>("POST", "/auth/logout"),
  me: () => request<{ user: User }>("GET", "/auth/me").then((r) => r.user),
  changePassword: (current: string, next: string) =>
    request<void>("POST", "/auth/password", { current, new: next }),
  listKeys: () => request<{ keys: APIKey[] }>("GET", "/auth/keys").then((r) => r.keys),
  createKey: (name: string) => request<{ key: APIKey; secret: string }>("POST", "/auth/keys", { name }),
  deleteKey: (id: number) => request<void>("DELETE", `/auth/keys/${id}`),
  devices: () => request<{ devices: Device[] }>("GET", "/devices").then((r) => r.devices),
  approveDevice: (code: string, viewerId: number | null) => request<{ device: Device }>("POST", "/devices/approve", { code, viewerId }).then((r) => r.device),
  setDeviceViewer: (id: number, viewerId: number | null) => request<{ device: Device }>("PUT", `/devices/${id}`, { viewerId }),
  removeDevice: (id: number) => request<void>("DELETE", `/devices/${id}`),
  system: () => request<SystemInfo>("GET", "/system"),
  importSettings: (data: unknown, sections: string[], dryRun = false) =>
    request<ImportResult>("POST", "/settings/import", { data, sections, dryRun }),
  updates: () => request<UpdateStatus>("GET", "/updates"),
  checkUpdates: () => request<UpdateStatus>("POST", "/updates/check"),
  applyUpdate: () => request<UpdateStatus>("POST", "/updates/apply"),
  saveUpdateSettings: (s: UpdateSettings) => request<UpdateStatus>("PUT", "/settings/updates", s),
  browseCatalogs: () => request<{ catalogs: BrowseCatalog[] }>("GET", "/browse").then((r) => r.catalogs),
  browse: (c: BrowseCatalog, genre: string, skip: number) => {
    const q = new URLSearchParams();
    if (genre) q.set("genre", genre);
    if (skip > 0) q.set("skip", String(skip));
    const qs = q.toString();
    return request<{ metas: BrowseItem[] }>("GET", `/browse/${c.supplierId}/${c.type}/${encodeURIComponent(c.id)}${qs ? "?" + qs : ""}`).then((r) => r.metas);
  },
  addonLinks: () => request<{ links: AddonLink[] }>("GET", "/addon").then((r) => r.links),
  newAddonLink: (userId: number) => request<{ url: string }>("POST", `/addon/${userId}`),
  deleteAddonLink: (userId: number) => request<void>("DELETE", `/addon/${userId}`),

  suppliers: () => request<{ suppliers: Supplier[] }>("GET", "/suppliers").then((r) => r.suppliers),
  supplierCatalog: () => request<{ addons: CatalogAddon[] }>("GET", "/suppliers/catalog").then((r) => r.addons),
  addSupplier: (url: string) => request<{ supplier: Supplier }>("POST", "/suppliers", { url }).then((r) => r.supplier),
  updateSupplier: (id: number, patch: { name?: string; enabled?: boolean; priority?: number; language?: string }) =>
    request<{ supplier: Supplier }>("PATCH", `/suppliers/${id}`, patch).then((r) => r.supplier),
  deleteSupplier: (id: number) => request<void>("DELETE", `/suppliers/${id}`),
  refreshSupplier: (id: number) => request<{ supplier: Supplier }>("POST", `/suppliers/${id}/refresh`).then((r) => r.supplier),
  testSupplier: (id: number) => request<SupplierTest>("POST", `/suppliers/${id}/test`),

  searchTitles: (q: string, type = "") =>
    request<{ results: MetaResult[] }>("GET", `/metadata/search?q=${encodeURIComponent(q)}${type ? `&type=${type}` : ""}`).then((r) => r.results),
  meta: (type: string, id: string) => request<{ meta: Meta }>("GET", `/metadata/${type}/${encodeURIComponent(id)}`).then((r) => r.meta),
  downloads: () => request<{ downloads: Download[]; port: number; network: NetworkStatus; free: number }>("GET", "/downloads"),
  addDownload: (d: NewDownload) => request<{ download: Download }>("POST", "/downloads", d).then((r) => r.download),
  pauseDownload: (id: number) => request<{ download: Download }>("POST", `/downloads/${id}/pause`),
  resumeDownload: (id: number) => request<{ download: Download }>("POST", `/downloads/${id}/resume`),
  removeDownload: (id: number, deleteData: boolean) => request<void>("DELETE", `/downloads/${id}${deleteData ? "?deleteData=true" : ""}`),
  alternatives: (id: number) => request<{ alternatives: Candidate[] }>("GET", `/downloads/${id}/alternatives`).then((r) => r.alternatives),
  replaceDownload: (id: number, key: string) => request<{ download: Download }>("POST", `/downloads/${id}/replace`, { key }).then((r) => r.download),
  downloadSettings: () => request<{ settings: DownloadSettings; port: number; network: NetworkStatus; free: number; trackerList: TrackerList }>("GET", "/settings/downloads"),
  saveDownloadSettings: (s: DownloadSettings) =>
    request<{ settings: DownloadSettings; port: number; network: NetworkStatus; free: number; trackerList: TrackerList }>("PUT", "/settings/downloads", s),
  onboarding: () => request<Onboarding>("GET", "/onboarding"),
  saveFolders: (download: string, library: string) => request<FoldersResult>("PUT", "/onboarding/folders", { download, library }),
  finishOnboarding: () => request<void>("POST", "/onboarding/done"),
  dlna: () => request<DlnaState>("GET", "/settings/dlna"),
  saveDlna: (s: DlnaSettings) => request<DlnaState>("PUT", "/settings/dlna", s),
  tvs: () => request<TV[]>("GET", "/dlna/tvs"),
  nameTV: (address: string, name: string) => request<TV[]>("PUT", `/dlna/tvs/${encodeURIComponent(address)}`, { name }),
  forgetTV: (address: string) => request<void>("DELETE", `/dlna/tvs/${encodeURIComponent(address)}`),
  viewers: () => request<Viewer[]>("GET", "/viewers"),
  saveViewer: (v: ViewerInput, id?: number) => request<Viewer>(id ? "PUT" : "POST", id ? `/viewers/${id}` : "/viewers", v),
  deleteViewer: (id: number) => request<void>("DELETE", `/viewers/${id}`),
  setViewerTitle: (id: number, titleId: string, on: boolean) => request<Viewer>(on ? "PUT" : "DELETE", `/viewers/${id}/titles/${encodeURIComponent(titleId)}`),
  mediaServers: () => request<MediaServer[]>("GET", "/mediaservers"),
  saveMediaServer: (m: MediaServerInput) =>
    m.id ? request<MediaServer>("PUT", `/mediaservers/${m.id}`, m) : request<MediaServer>("POST", "/mediaservers", m),
  deleteMediaServer: (id: string) => request<void>("DELETE", `/mediaservers/${id}`),
  testMediaServer: (m: MediaServerInput) => request<{ ok: boolean; error?: string }>("POST", "/mediaservers/test", m),
  refreshMediaServers: () => request<MediaServer[]>("POST", "/mediaservers/refresh"),
  blocklist: () => request<{ blocklist: BlockedRelease[] }>("GET", "/blocklist").then((r) => r.blocklist),
  unblock: (b: BlockedRelease) => request<void>("DELETE", "/blocklist", { infoHash: b.infoHash, fileIdx: b.fileIdx, itemId: b.itemId }),

  importDownload: (id: number) => request<{ queued: boolean }>("POST", `/downloads/${id}/import`),
  library: (title = "") => request<{ files: MediaFile[]; libraryDir: string }>("GET", `/library${title ? `?title=${encodeURIComponent(title)}` : ""}`),
  fetchSubtitles: (id: number) => request<{ results: SubtitleResult[]; file: MediaFile }>("POST", `/library/${id}/subtitles`),
  subtitles: (id: number) => request<SubtitleChange>("GET", `/files/${id}/subtitles`),
  subtitleOffers: (id: number, lang: string) => request<{ offers: SubtitleOffer[] }>("GET", `/files/${id}/subtitles/offers?lang=${encodeURIComponent(lang)}`).then((r) => r.offers),
  useSubtitle: (id: number, o: SubtitleOffer) => request<SubtitleChange>("POST", `/files/${id}/subtitles/use`, { key: o.key, lang: o.lang }),
  uploadSubtitle: (id: number, lang: string, file: File) => request<SubtitleChange>("POST", `/files/${id}/subtitles/upload?lang=${encodeURIComponent(lang)}`, file),
  moveSubtitle: (id: number, sub: number, shiftMs: number) => request<SubtitleChange>("PUT", `/files/${id}/subtitles/${sub}`, { shiftMs }),
  deleteSubtitle: (id: number, sub: number) => request<SubtitleChange>("DELETE", `/files/${id}/subtitles/${sub}`),
  audio: (id: number) => request<FileAudio>("GET", `/files/${id}/audio`),
  changeAudio: (id: number, version: string, keep: number[]) => request<FileAudio>("POST", `/files/${id}/audio`, { version, keep }),
  stopAudio: (id: number) => request<FileAudio>("DELETE", `/files/${id}/audio`),
  // The library check; audio is the language for titles that have none set.
  check: (method: "GET" | "POST", audio: string) => request<LibraryCheck>(method, `/library/check?audio=${encodeURIComponent(audio)}`),
  fixMany: (what: "subtitles" | "audio" | "releases" | "replace", ids: number[], audio: string) => request<LibraryCheck>("POST", `/library/check/${what}?audio=${encodeURIComponent(audio)}`, { ids }),
  stopMany: (what: "subtitles" | "audio" | "releases", audio: string) => request<LibraryCheck>("DELETE", `/library/check/${what}?audio=${encodeURIComponent(audio)}`),
  match: (method: "POST" | "DELETE", audio: string) => request<LibraryCheck>(method, `/library/check/match?audio=${encodeURIComponent(audio)}`),
  repairSubtitles: (ids: number[], audio: string) => request<LibraryCheck>("POST", `/library/check/match/repair?audio=${encodeURIComponent(audio)}`, { ids }),
  cancelReplacement: (id: number, audio: string) => request<LibraryCheck>("DELETE", `/files/${id}/replacement?audio=${encodeURIComponent(audio)}`),
  activity: (limit = 200) => request<{ activity: Activity[] }>("GET", `/activity?limit=${limit}`).then((r) => r.activity),
  librarySettings: () => request<{ settings: LibrarySettings; libraryDir: string }>("GET", "/settings/library"),
  saveLibrarySettings: (s: Partial<LibrarySettings>) => request<{ settings: LibrarySettings; libraryDir: string }>("PUT", "/settings/library", s),
  music: () => request<{ albums: MusicAlbum[]; status: MusicStatus }>("GET", "/music"),
  musicStatus: () => request<MusicStatus>("GET", "/music/status"),
  musicAlbum: (id: number) => request<{ album: MusicAlbum; tracks: MusicTrack[] }>("GET", `/music/albums/${id}`),
  scanMusic: () => request<void>("POST", "/music/scan"),
  importMusic: (folder: string, artist: string, album: string, year: number) => request<void>("POST", "/music/import", { folder, artist, album, year }),
  addMusicMagnet: (magnet: string) => request<{ download: Download }>("POST", "/music/torrents", { magnet }),
  addMusicTorrent: (file: Blob) => request<{ download: Download }>("POST", "/music/torrents", new Blob([file], { type: "application/x-bittorrent" })),
  searchArchive: (q: string) => request<{ albums: ArchiveAlbum[]; total: number }>("GET", `/music/archive?q=${encodeURIComponent(q)}`),
  fetchArchive: (a: Pick<MusicFetch, "id" | "format" | "artist" | "title">) =>
    request<void>("POST", "/music/archive", { id: a.id, format: a.format, artist: a.artist, title: a.title }),
  cancelArchive: (id: string) => request<void>("DELETE", `/music/archive/${encodeURIComponent(id)}`),
  saveMusicSettings: (s: MusicSettings) => request<MusicSettings>("PUT", "/settings/music", s),
  languages: () => request<{ languages: Language[] }>("GET", "/languages").then((r) => r.languages),

  streams: (type: string, id: string, profileId?: number) =>
    request<StreamSearch>("GET", `/streams/${type}/${id}${profileId ? `?profile=${profileId}` : ""}`),

  profiles: () => request<{ profiles: Profile[]; resolutions: string[] }>("GET", "/profiles"),
  saveProfile: (p: Partial<Profile>) =>
    (p.id ? request<{ profile: Profile }>("PUT", `/profiles/${p.id}`, { ...p, id: undefined }) : request<{ profile: Profile }>("POST", "/profiles", p)).then((r) => r.profile),
  deleteProfile: (id: number) => request<void>("DELETE", `/profiles/${id}`),
  titles: () => request<{ titles: Tracked[] }>("GET", "/titles").then((r) => r.titles),
  trackedByImdb: (imdb: string) => request<{ title: Tracked; items: Item[] }>("GET", `/titles/by-imdb/${imdb}`),
  track: (b: { imdbId: string; type: string; profileId: number; monitor: string; seasons?: number[] }) =>
    request<{ title: Tracked; items: Item[] }>("POST", "/titles", b),
  updateTracked: (id: number, b: { profileId: number; monitor: string; seasons: number[] }) =>
    request<{ title: Tracked; items: Item[] }>("PATCH", `/titles/${id}`, b),
  untrack: (id: number) => request<void>("DELETE", `/titles/${id}`),
  searchTitleNow: (id: number) => request<void>("POST", `/titles/${id}/search`),
  searchItemNow: (id: number) => request<void>("POST", `/items/${id}/search`),
  setItemMonitored: (id: number, monitored: boolean) => request<{ item: Item }>("PATCH", `/items/${id}`, { monitored }),
  setSeasonMonitored: (titleId: number, season: number, monitored: boolean) =>
    request<{ title: Tracked; items: Item[] }>("PATCH", `/titles/${titleId}/seasons/${season}`, { monitored }),
};
