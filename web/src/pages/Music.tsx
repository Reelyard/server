import { useCallback, useEffect, useRef, useState, type DragEvent, type FormEvent } from "react";
import { Link } from "react-router";
import { api, type MusicAlbum, type MusicFetch, type MusicProblem, type MusicStatus } from "../api";
import { ArchiveSearch } from "../components/Archive";
import { Icon } from "../components/PlayerBar";
import { coverURL, playAlbum } from "../player";
import { fromDrop, fromInput, uploadMusic, usable, type Picked } from "../upload";

export function Cover({ album, className = "" }: { album: Pick<MusicAlbum, "id" | "title" | "cover">; className?: string }) {
  const [failed, setFailed] = useState("");
  if (!album.cover || failed === album.cover) {
    return (
      <div className={`grid aspect-square place-items-center overflow-hidden rounded-lg bg-deep-soft p-2 text-center text-sm font-medium text-deep ${className}`}>
        {album.title}
      </div>
    );
  }
  return (
    <img
      src={coverURL(album)}
      alt=""
      loading="lazy"
      onError={() => setFailed(album.cover!)}
      className={`aspect-square w-full rounded-lg bg-bg object-cover ${className}`}
    />
  );
}

// useMusicEvents calls reload whenever the music library changed, and
// onFetches with the downloads from the Internet Archive as they progress.
export function useMusicEvents(reload: () => void, onFetches?: (list: MusicFetch[]) => void) {
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const es = new EventSource("/api/v1/stream");
    es.addEventListener("music", () => {
      clearTimeout(timer); // several changes come close together
      timer = setTimeout(reload, 300);
    });
    if (onFetches) es.addEventListener("music-fetches", (e) => onFetches(JSON.parse((e as MessageEvent).data)));
    return () => {
      clearTimeout(timer);
      es.close();
    };
  }, [reload, onFetches]);
}

export default function Music() {
  const [albums, setAlbums] = useState<MusicAlbum[] | null>(null);
  const [status, setStatus] = useState<MusicStatus | null>(null);
  const [fetches, setFetches] = useState<MusicFetch[]>([]);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<"artist" | "added">("artist");

  const load = useCallback(() => {
    api.music().then((r) => (setAlbums(r.albums), setStatus(r.status), setFetches(r.status.fetches), setError(""))).catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);
  useMusicEvents(load, setFetches);

  const words = filter.toLowerCase().split(/\s+/).filter(Boolean);
  const shown = (albums ?? []).filter((a) => words.every((w) => `${a.artist} ${a.title} ${a.year ?? ""}`.toLowerCase().includes(w)));
  if (sort === "added") shown.sort((a, b) => b.addedAt.localeCompare(a.addedAt));

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="eyebrow">Music</p>
          <h1 className="mt-1 text-2xl font-semibold tracking-tight">Music library</h1>
          <p className="mt-1 text-muted">
            {albums && albums.length > 0
              ? `${albums.length} ${albums.length === 1 ? "album" : "albums"}, ${albums.reduce((n, a) => n + a.tracks, 0)} songs`
              : "Albums you own, sorted by artist with covers and clean names."}
          </p>
        </div>
        {status?.tools && (
          <button className="btn-ghost" disabled={status.busy !== ""} onClick={() => api.scanMusic().catch((e) => setError(e.message))}>
            {status.busy === "scanning" ? "Scanning…" : status.busy === "importing" ? "Importing…" : "Scan again"}
          </button>
        )}
      </header>
      {error && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p>}
      {status && !status.tools && (
        <p role="alert" className="rounded-lg bg-accent-soft px-3 py-2 text-sm text-accent">
          The music library needs ffmpeg (with ffprobe) to read songs. Install it and restart Reelyard.
        </p>
      )}
      {status?.tools && <AddMusic status={status} />}
      {status?.tools && <ArchiveSearch fetches={fetches} />}
      {status?.problems.map((p) => <Problem key={p.folder + p.reason} problem={p} importDir={status.importDir} />)}
      {!albums && !error && <p className="text-muted">Loading…</p>}
      {albums && albums.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <label htmlFor="music-filter" className="sr-only">Filter by artist or album</label>
          <input id="music-filter" type="search" className="input max-w-xs" placeholder="Artist or album" value={filter} onChange={(e) => setFilter(e.target.value)} />
          <div className="flex gap-1.5" role="group" aria-label="Order">
            {(["artist", "added"] as const).map((v) => (
              <button
                key={v}
                aria-pressed={sort === v}
                onClick={() => setSort(v)}
                className={`rounded-full border px-3 py-1 text-sm ${sort === v ? "border-ink bg-ink text-bg" : "border-line bg-surface hover:bg-bg"}`}
              >
                {v === "artist" ? "By artist" : "Newest first"}
              </button>
            ))}
          </div>
        </div>
      )}
      {albums && albums.length > 0 && shown.length === 0 && <p className="text-muted">Nothing matches “{filter}”.</p>}
      {shown.length > 0 && (
        <ul className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
          {shown.map((a) => (
            <li key={a.id} className="group relative">
              <Link to={`/music/${a.id}`} className="flex flex-col gap-1 rounded-lg focus-visible:outline-2 focus-visible:outline-accent">
                <Cover album={a} className="transition-opacity group-hover:opacity-85" />
                <span className="mt-0.5 text-sm leading-snug font-medium">{a.title}</span>
                <span className="text-xs text-muted">{a.artist}{a.year ? ` · ${a.year}` : ""}</span>
              </Link>
              {/* As tall as the cover, so the button sits in its corner. */}
              <div className="pointer-events-none absolute inset-x-0 top-0 flex aspect-square items-end justify-end p-2">
                <button
                  aria-label={`Play ${a.title}`}
                  onClick={() => playAlbum(a.id).catch((e) => setError(e.message))}
                  className="pointer-events-auto grid h-10 w-10 place-items-center rounded-full bg-deep text-surface shadow-md transition-opacity group-hover:opacity-100 focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent [@media(hover:hover)]:opacity-0"
                >
                  <Icon name="play" />
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function AddMusic({ status }: { status: MusicStatus }) {
  const [over, setOver] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [magnet, setMagnet] = useState("");
  const [torrentAdded, setTorrentAdded] = useState(false);
  const abort = useRef<AbortController | null>(null);
  const files = useRef<HTMLInputElement>(null);
  const folder = useRef<HTMLInputElement>(null);
  useEffect(() => () => abort.current?.abort(), []);

  async function addTorrents(torrents: Picked[]) {
    try {
      for (const t of torrents) await api.addMusicTorrent(t.file);
      setTorrentAdded(true);
    } catch (e) {
      setMsg({ ok: false, text: e instanceof Error ? e.message : "Couldn't add the torrent." });
    }
  }

  async function addMagnet(e: FormEvent) {
    e.preventDefault();
    setMsg(null);
    setTorrentAdded(false);
    try {
      await api.addMusicMagnet(magnet);
      setMagnet("");
      setTorrentAdded(true);
    } catch (err) {
      setMsg({ ok: false, text: err instanceof Error ? err.message : "Couldn't add the torrent." });
    }
  }

  async function add(all: Picked[]) {
    setTorrentAdded(false);
    const torrents = all.filter((p) => /\.torrent$/i.test(p.path));
    const picked = all.filter((p) => !torrents.includes(p));
    if (torrents.length > 0) {
      setMsg(null);
      await addTorrents(torrents);
      if (picked.length === 0) return;
    }
    const list = usable(picked);
    if (list.length === 0) return setMsg({ ok: false, text: "There is no music in what you picked." });
    setMsg(null);
    setProgress(0);
    abort.current = new AbortController();
    try {
      await uploadMusic(list, setProgress, abort.current.signal);
      setMsg({ ok: true, text: "Uploaded. New albums appear below in a moment." });
    } catch (e) {
      const cancelled = e instanceof DOMException && e.name === "AbortError";
      setMsg({ ok: cancelled, text: cancelled ? "Upload cancelled. Nothing was added." : e instanceof Error ? e.message : "The upload failed." });
    } finally {
      setProgress(null);
    }
  }

  function drop(e: DragEvent) {
    e.preventDefault();
    setOver(false);
    if (progress === null) fromDrop(e.dataTransfer).then(add, () => setMsg({ ok: false, text: "Couldn't read what you dropped." }));
  }

  return (
    <section
      aria-label="Add music"
      onDragOver={(e) => (e.preventDefault(), setOver(true))}
      onDragLeave={() => setOver(false)}
      onDrop={drop}
      className={`card flex flex-col gap-3 border-dashed p-5 ${over ? "border-deep bg-deep-soft" : ""}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h2 className="font-semibold">Add music</h2>
          <p className="text-sm text-muted">Drop albums here: folders, songs, the .zip a store gives you, or a .torrent file.</p>
        </div>
        {progress === null ? (
          <div className="flex flex-wrap gap-2">
            <button className="btn-primary" onClick={() => files.current?.click()}>Choose files</button>
            <button className="btn-ghost" onClick={() => folder.current?.click()}>Choose a folder</button>
          </div>
        ) : (
          <button className="btn-ghost" onClick={() => abort.current?.abort()}>Cancel</button>
        )}
      </div>
      <input ref={files} type="file" multiple hidden accept="audio/*,.flac,.m4a,.opus,.ape,.wv,.dsf,.zip,.torrent" onChange={(e) => (e.target.files && add(fromInput(e.target.files)), (e.target.value = ""))} />
      <input ref={(el) => ((folder.current = el), el?.setAttribute("webkitdirectory", ""))} type="file" hidden onChange={(e) => (e.target.files && add(fromInput(e.target.files)), (e.target.value = ""))} />
      {progress !== null && (
        <div className="flex items-center gap-3 text-sm">
          <progress className="h-2 flex-1 accent-[var(--hb-deep)]" value={progress} max={1} aria-label="Upload" />
          <span className="tabular-nums text-muted">{Math.floor(progress * 100)}%</span>
        </div>
      )}
      <form onSubmit={addMagnet} className="flex flex-wrap gap-2">
        <label htmlFor="magnet" className="sr-only">Magnet link</label>
        <input id="magnet" className="input min-w-0 flex-1 basis-56" placeholder="Or paste a magnet link" autoComplete="off" spellCheck={false} value={magnet} onChange={(e) => setMagnet(e.target.value)} />
        <button className="btn-ghost" disabled={!magnet.trim()}>Download</button>
      </form>
      {torrentAdded && (
        <p role="status" className="rounded-lg bg-ok-soft px-3 py-2 text-sm text-ok">
          Added to <Link to="/downloads" className="underline">Downloads</Link>. The album appears below once it's finished.
        </p>
      )}
      {msg && <p role="status" className={`rounded-lg px-3 py-2 text-sm ${msg.ok ? "bg-ok-soft text-ok" : "bg-bad-soft text-bad"}`}>{msg.text}</p>}
      <p className="text-xs text-muted">
        Or copy albums into <span className="font-mono break-all">{status.importDir}</span> on the server. They move into the library about half a minute after copying ends.
        {status.waiting > 0 && ` Waiting for ${status.waiting} ${status.waiting === 1 ? "folder" : "folders"} to finish copying.`}
      </p>
    </section>
  );
}

function Problem({ problem: p, importDir }: { problem: MusicProblem; importDir: string }) {
  const [artist, setArtist] = useState(p.guess.artist);
  const [album, setAlbum] = useState(p.guess.album);
  const [year, setYear] = useState(p.guess.year ? String(p.guess.year) : "");
  const [state, setState] = useState<"" | "busy" | "sent">("");
  const [error, setError] = useState("");
  const id = "names-" + p.folder;
  const name = p.folder.replace(/^upload-[a-z0-9]+\/?/, "") || (p.folder ? "Your upload" : "Loose songs");

  async function submit(e: FormEvent) {
    e.preventDefault();
    setState("busy");
    setError("");
    try {
      await api.importMusic(p.folder, artist, album, Number(year) || 0);
      setState("sent");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Couldn't import it.");
      setState("");
    }
  }

  return (
    <section className="card flex flex-col gap-3 p-5">
      <div>
        <h2 className="font-semibold break-words">{name}: not added</h2>
        <p className="text-sm text-muted">{p.reason[0].toUpperCase() + p.reason.slice(1)}.</p>
        <p className="mt-1 text-xs text-muted">Still in <span className="font-mono break-all">{importDir}{p.folder && "/" + p.folder}</span></p>
      </div>
      {p.needsNames && (
        <form onSubmit={submit} className="flex flex-wrap items-end gap-3">
          <div className="min-w-40 flex-1">
            <label className="label" htmlFor={id + "a"}>Artist</label>
            <input id={id + "a"} className="input" required value={artist} onChange={(e) => setArtist(e.target.value)} />
          </div>
          <div className="min-w-40 flex-1">
            <label className="label" htmlFor={id + "b"}>Album</label>
            <input id={id + "b"} className="input" required value={album} onChange={(e) => setAlbum(e.target.value)} />
          </div>
          <div className="w-24">
            <label className="label" htmlFor={id + "y"}>Year</label>
            <input id={id + "y"} className="input" inputMode="numeric" pattern="[12][0-9]{3}" placeholder="Optional" title="Four digits" value={year} onChange={(e) => setYear(e.target.value)} />
          </div>
          <button className="btn-primary" disabled={state !== ""}>{state ? "Adding…" : "Add to library"}</button>
        </form>
      )}
      {error && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p>}
    </section>
  );
}
