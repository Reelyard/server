import { useSyncExternalStore } from "react";
import { api, type MusicAlbum, type MusicTrack } from "./api";

// The music player: one <audio> element that outlives the pages, and the
// queue it plays. It isn't React state, so that a click plays at once
// (phones only allow sound that starts in the click itself).

export type Song = {
  key: number; // this place in the queue; a song can be in it twice
  order: number; // where it goes when shuffle is turned off
  id: number;
  title: string;
  artist: string;
  codec: string;
  durationSec: number;
  album: Pick<MusicAlbum, "id" | "title" | "artist" | "cover">;
};
export type Repeat = "off" | "all" | "one";
type State = {
  queue: Song[];
  index: number;
  playing: boolean; // or about to, once it has loaded
  loading: boolean;
  shuffle: boolean;
  repeat: Repeat;
  volume: number; // 0..1
  message: string;
};

const EMPTY: State = { queue: [], index: 0, playing: false, loading: false, shuffle: false, repeat: "off", volume: 1, message: "" };
const SAVED = "reelyard.player";
// A silent sound: playing it in a click lets later songs start by themselves.
const SILENCE = "data:audio/wav;base64,UklGRiwAAABXQVZFZm10IBAAAAABAAEAQB8AAIA+AAACABAAZGF0YQgAAAAAAAAAAAAAAA==";
// Formats every browser plays: when one of these fails, it's the file.
const COMMON = new Set(["mp3", "flac", "aac"]);

export function songs(album: MusicAlbum, tracks: MusicTrack[]): Omit<Song, "key" | "order">[] {
  const { id, title, artist, cover } = album;
  return tracks.map((t) => ({ id: t.id, title: t.title, artist: t.artist || artist, codec: t.codec, durationSec: t.durationSec, album: { id, title, artist, cover } }));
}

function mixed<T>(list: T[]): T[] {
  const out = [...list];
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [out[i], out[j]] = [out[j], out[i]];
  }
  return out;
}

class Player {
  private state: State = EMPTY;
  private listeners = new Set<() => void>();
  private audio = new Audio();
  private user = 0;
  private lastKey = 0;
  private loaded = 0; // key of the song the audio element has; 0 = none
  private converted = false; // it's playing the server's FLAC version
  private resumeAt = 0; // where to start once the song has loaded
  private failures = 0; // songs in a row that didn't play
  private cantPlay = new Set<string>(); // codecs this browser turned out not to play
  private prepared = 0; // key of the song the server was asked to convert early
  private savedAt = 0;
  private tabs = "BroadcastChannel" in window ? new BroadcastChannel(SAVED) : null;

  constructor() {
    const a = this.audio;
    a.preload = "auto";
    const on = (type: string, fn: () => void) => a.addEventListener(type, () => this.loaded && fn());
    on("playing", () => {
      this.failures = 0;
      if (this.converted && !COMMON.has(this.current!.codec)) this.cantPlay.add(this.current!.codec);
      this.set({ playing: true, loading: false });
      this.tabs?.postMessage("playing");
    });
    on("waiting", () => this.set({ loading: true }));
    on("canplay", () => this.set({ loading: false }));
    // Paused by the phone (a call, headphones out), not by us.
    on("pause", () => a.paused && !a.ended && !a.error && this.set({ playing: false }));
    on("ended", () => this.ended());
    on("error", () => this.failed());
    on("loadedmetadata", () => {
      if (this.resumeAt) a.currentTime = this.resumeAt;
      this.resumeAt = 0;
    });
    on("timeupdate", () => {
      this.prepareNext();
      if (Date.now() - this.savedAt > 5000) this.save();
    });
    for (const t of ["durationchange", "seeked", "ratechange"]) on(t, () => this.tellSystem());
    window.addEventListener("pagehide", () => this.save());
    this.tabs?.addEventListener("message", () => this.pause());

    const ms = navigator.mediaSession;
    if (ms) {
      ms.setActionHandler("play", () => this.play());
      ms.setActionHandler("pause", () => this.pause());
      ms.setActionHandler("previoustrack", () => this.previous());
      ms.setActionHandler("nexttrack", () => this.next());
      ms.setActionHandler("seekto", (d) => d.seekTime !== undefined && this.seek(d.seekTime));
    }
  }

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => void this.listeners.delete(fn);
  };
  get = () => this.state;
  get current(): Song | undefined {
    return this.state.queue[this.state.index];
  }
  onTime = (fn: () => void) => {
    const types = ["timeupdate", "durationchange", "seeked", "emptied"];
    types.forEach((t) => this.audio.addEventListener(t, fn));
    return () => types.forEach((t) => this.audio.removeEventListener(t, fn));
  };
  get position() {
    return this.isLoaded && !this.resumeAt ? this.audio.currentTime : this.resumeAt;
  }
  get duration() {
    const d = this.audio.duration;
    return this.isLoaded && isFinite(d) && d > 0 ? d : (this.current?.durationSec ?? 0);
  }
  private get isLoaded() {
    return this.loaded !== 0 && this.loaded === this.current?.key;
  }

  private set(s: Partial<State>) {
    const before = this.state;
    if ((Object.keys(s) as (keyof State)[]).every((k) => before[k] === s[k])) return;
    this.state = { ...before, ...s };
    if (this.state.queue !== before.queue || this.state.index !== before.index || this.state.playing !== before.playing) this.tellSystem();
    this.listeners.forEach((fn) => fn());
  }

  // tellSystem fills in the phone's lock screen and the keyboard's media keys.
  private tellSystem() {
    const c = this.current;
    document.title = c && this.state.playing ? `${c.title} · ${c.artist}` : "Reelyard";
    const ms = navigator.mediaSession;
    if (!ms) return;
    ms.playbackState = !c ? "none" : this.state.playing ? "playing" : "paused";
    if (!c) return void (ms.metadata = null);
    if (ms.metadata?.title !== c.title || ms.metadata.album !== c.album.title || ms.metadata.artist !== c.artist) {
      ms.metadata = new MediaMetadata({
        title: c.title, artist: c.artist, album: c.album.title,
        artwork: c.album.cover ? [{ src: new URL(coverURL(c.album), location.href).href }] : [],
      });
    }
    const duration = this.duration;
    if (duration > 0) ms.setPositionState?.({ duration, position: Math.min(this.position, duration), playbackRate: 1 });
  }

  // ---- saved between visits ----

  // open brings back the queue this user left, paused.
  open(user: number) {
    if (this.user === user) return;
    this.user = user;
    try {
      const s = JSON.parse(localStorage.getItem(SAVED) ?? "null");
      if (s?.user !== user || !Array.isArray(s.queue)) return;
      this.lastKey = Math.max(0, ...s.queue.map((q: Song) => q.key));
      this.resumeAt = Number(s.position) || 0;
      this.audio.volume = s.volume;
      this.set({ queue: s.queue, index: Math.min(s.index, Math.max(0, s.queue.length - 1)), shuffle: !!s.shuffle, repeat: s.repeat, volume: s.volume });
    } catch {
      /* nothing usable saved */
    }
  }

  // close stops the music: the user signed out.
  close() {
    this.user = 0;
    this.unload();
    this.audio.volume = 1;
    this.set(EMPTY);
  }

  private save() {
    if (!this.user) return;
    this.savedAt = Date.now();
    const { queue, index, shuffle, repeat, volume } = this.state;
    try {
      localStorage.setItem(SAVED, JSON.stringify({ user: this.user, queue, index, shuffle, repeat, volume, position: this.position }));
    } catch {
      /* no room, or not allowed: the queue lasts as long as the page */
    }
  }

  // ---- playing ----

  // allowSound must run in a click when the song isn't known yet.
  allowSound() {
    if (this.loaded || this.audio.src) return;
    this.audio.src = SILENCE;
    this.audio.play().catch(() => {});
  }

  private url(c: Song) {
    return `/api/v1/play/music/${c.id}${this.converted ? "?as=flac" : ""}`;
  }

  private load(at = 0, converted?: boolean) {
    const c = this.current;
    if (!c) return;
    this.converted = converted ?? this.cantPlay.has(c.codec);
    this.loaded = c.key;
    this.resumeAt = at;
    this.audio.src = this.url(c);
  }

  private unload() {
    this.loaded = 0;
    this.resumeAt = 0;
    this.audio.pause();
    this.audio.removeAttribute("src");
    this.audio.load();
  }

  play() {
    if (!this.current) return;
    if (!this.isLoaded || this.audio.error) this.load(this.position);
    this.set({ playing: true, message: "" });
    this.audio.play().catch((e: DOMException) => {
      // Not allowed without a click. Other failures arrive as "error".
      if (e.name === "NotAllowedError") this.set({ playing: false, loading: false });
    });
  }

  pause() {
    this.audio.pause();
    this.set({ playing: false, loading: false });
    this.save();
  }

  toggle() {
    if (this.state.playing) this.pause();
    else this.play();
  }

  seek(sec: number) {
    if (this.isLoaded && this.audio.readyState > 0) this.audio.currentTime = sec;
    else this.resumeAt = sec;
    this.tellSystem();
    this.listeners.forEach((fn) => fn());
  }

  setVolume(volume: number) {
    this.audio.volume = volume;
    this.set({ volume });
    this.save();
  }

  // go moves to a place in the queue and plays it.
  go(index: number) {
    if (!this.state.queue[index]) return;
    this.resumeAt = 0;
    this.loaded = 0;
    this.set({ index });
    this.play();
    this.save();
  }

  next() {
    const { index, queue } = this.state;
    if (index + 1 < queue.length) this.go(index + 1);
    else if (this.state.repeat === "off") this.stopAtEnd();
    else this.go(0);
  }

  previous() {
    const { index } = this.state;
    if (this.position > 3 || index === 0) {
      this.seek(0);
      this.play();
    } else this.go(index - 1);
  }

  private stopAtEnd() {
    this.unload();
    this.set({ index: 0, playing: false, loading: false });
    this.save();
  }

  private ended() {
    if (this.state.repeat === "one") {
      this.audio.currentTime = 0;
      this.play();
    } else this.next();
  }

  private async failed() {
    const c = this.current;
    const key = this.loaded;
    if (!c || key !== c.key) return;
    const at = this.position;
    const wanted = this.state.playing;
    if (this.audio.error?.code !== MediaError.MEDIA_ERR_NETWORK && !this.converted) {
      this.load(at, true);
      this.set({ loading: true });
      if (wanted) this.audio.play().catch(() => {});
      return;
    }
    this.resumeAt = at;
    // Is it the song, or is the server gone? (Signed out shows the sign-in page.)
    const up = await api.me().then(() => true, () => false);
    if (this.loaded !== key) return; // the user went on
    if (!up || this.audio.error?.code === MediaError.MEDIA_ERR_NETWORK) {
      this.set({ playing: false, loading: false, message: "Lost the connection to Reelyard. Press play to go on." });
      return;
    }
    this.failures++;
    const message = `Couldn't play “${c.title}”. The file may be missing or damaged.`;
    const last = this.state.index + 1 >= this.state.queue.length;
    if (wanted && !last && this.failures < 3) {
      this.next();
      this.set({ message });
      setTimeout(() => this.state.message === message && this.set({ message: "" }), 10_000);
    } else this.set({ playing: false, loading: false, message });
  }

  // prepareNext has the server convert the next song before it's needed.
  private prepareNext() {
    const n = this.state.queue[this.state.index + 1];
    if (!n || this.prepared === n.key || !this.cantPlay.has(n.codec) || this.duration - this.position > 60) return;
    this.prepared = n.key;
    fetch(`/api/v1/play/music/${n.id}?as=flac`, { method: "HEAD" }).catch(() => {});
  }

  // ---- the queue ----

  private entries(list: Omit<Song, "key" | "order">[], order: (i: number) => number): Song[] {
    return list.map((s, i) => ({ ...s, key: ++this.lastKey, order: order(i) }));
  }

  // playNow replaces the queue. With shuffle on, the rest is mixed.
  playNow(list: Omit<Song, "key" | "order">[], start = 0, shuffle = this.state.shuffle) {
    let queue = this.entries(list, (i) => i);
    if (shuffle) {
      const first = queue[start];
      queue = [first, ...mixed(queue.filter((q) => q !== first))];
      start = 0;
    }
    this.failures = 0;
    this.set({ queue, shuffle });
    this.go(start);
  }

  // add puts songs after the current one, or at the end.
  add(list: Omit<Song, "key" | "order">[], where: "next" | "end") {
    const { queue, index } = this.state;
    const top = Math.max(-1, ...queue.map((q) => q.order));
    const c = this.current;
    const at = where === "next" && c ? index + 1 : queue.length;
    const following = Math.min(top + 1, ...queue.filter((q) => c && q.order > c.order).map((q) => q.order));
    const songs = this.entries(list, (i) =>
      where === "next" && c ? c.order + ((following - c.order) * (i + 1)) / (list.length + 1) : top + 1 + i);
    this.set({ queue: [...queue.slice(0, at), ...songs, ...queue.slice(at)] });
    this.save();
  }

  remove(key: number) {
    const { queue, index, playing } = this.state;
    const at = queue.findIndex((q) => q.key === key);
    if (at < 0) return;
    const left = queue.filter((q) => q.key !== key);
    if (at !== index) {
      this.set({ queue: left, index: at < index ? index - 1 : index });
    } else if (left.length === 0) {
      return this.clear();
    } else {
      this.unload();
      this.set({ queue: left, index: Math.min(index, left.length - 1) });
      if (playing && at < left.length) this.play();
      else this.set({ playing: false, loading: false });
    }
    this.save();
  }

  clear() {
    this.unload();
    this.set({ queue: [], index: 0, playing: false, loading: false, message: "" });
    this.save();
  }

  setShuffle(shuffle: boolean) {
    const c = this.current;
    const { queue } = this.state;
    if (!c) return this.set({ shuffle });
    const next = shuffle ? [c, ...mixed(queue.filter((q) => q !== c))] : [...queue].sort((a, b) => a.order - b.order);
    this.set({ shuffle, queue: next, index: next.indexOf(c) });
    this.save();
  }

  cycleRepeat() {
    this.set({ repeat: ({ off: "all", all: "one", one: "off" } as const)[this.state.repeat] });
    this.save();
  }
}

export function coverURL(a: Pick<MusicAlbum, "id" | "cover">) {
  return `/api/v1/music/albums/${a.id}/cover?f=${encodeURIComponent(a.cover ?? "")}`;
}

export const player = new Player();
export const usePlayer = () => useSyncExternalStore(player.subscribe, player.get);

// playAlbum plays an album from a list, where its songs aren't known yet.
export async function playAlbum(id: number) {
  player.allowSound();
  const r = await api.musicAlbum(id);
  if (r.tracks.length > 0) player.playNow(songs(r.album, r.tracks));
}
