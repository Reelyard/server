import { useState, type FormEvent } from "react";
import { api, type ArchiveAlbum, type MusicFetch } from "../api";
import { bytes } from "../format";

const KIND: Record<ArchiveAlbum["kind"], string> = { concert: "Concert", netlabel: "Free release", record: "Old record" };
const FORMAT = { flac: "FLAC", mp3: "MP3" };

// ArchiveSearch finds free albums on the Internet Archive and downloads them.
export function ArchiveSearch({ fetches }: { fetches: MusicFetch[] }) {
  const [query, setQuery] = useState("");
  const [found, setFound] = useState<{ q: string; albums: ArchiveAlbum[]; total: number } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function search(e: FormEvent) {
    e.preventDefault();
    const q = query.trim();
    if (!q) return;
    setBusy(true);
    setError("");
    try {
      setFound({ q, ...(await api.searchArchive(q)) });
    } catch (err) {
      setFound(null);
      setError(err instanceof Error ? err.message : "The search failed.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-label="Internet Archive" className="card flex flex-col gap-3 p-5">
      <div>
        <h2 className="font-semibold">Free music from the Internet Archive</h2>
        <p className="text-sm text-muted">Concerts of bands that allow sharing, free releases from small labels, and records from the early 1900s. Not current chart albums.</p>
      </div>
      <form onSubmit={search} role="search" className="flex flex-wrap gap-2">
        <label htmlFor="archive-q" className="sr-only">Artist, place or year</label>
        <input id="archive-q" type="search" className="input min-w-0 flex-1 basis-56" placeholder="Artist, place or year" value={query} onChange={(e) => setQuery(e.target.value)} />
        <button className="btn-primary" disabled={busy || !query.trim()}>{busy ? "Searching…" : "Search"}</button>
        {found && <button type="button" className="btn-ghost" onClick={() => (setFound(null), setQuery(""))}>Clear</button>}
      </form>
      {error && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p>}
      {fetches.length > 0 && (
        <ul aria-label="Downloading from the Internet Archive" className="divide-y divide-line rounded-lg border border-line">
          {fetches.map((f) => <FetchRow key={f.id} f={f} />)}
        </ul>
      )}
      {found && (
        <>
          <p role="status" className="text-sm text-muted">
            {found.albums.length === 0
              ? `Nothing free for “${found.q}”.`
              : found.total > found.albums.length
                ? `The ${found.albums.length} most downloaded of ${found.total.toLocaleString()}. Add a year or place to narrow it down.`
                : `${found.albums.length} found.`}
          </p>
          {found.albums.length > 0 && (
            <ul className="relative max-h-[32rem] divide-y divide-line overflow-y-auto rounded-lg border border-line">
              {found.albums.map((a) => <Result key={a.id} a={a} fetching={fetches.some((f) => f.id === a.id)} />)}
            </ul>
          )}
        </>
      )}
    </section>
  );
}

function Result({ a, fetching }: { a: ArchiveAlbum; fetching: boolean }) {
  const [asked, setAsked] = useState(false);
  const [error, setError] = useState("");

  async function get(format: "flac" | "mp3") {
    setAsked(true);
    setError("");
    try {
      await api.fetchArchive({ id: a.id, format, artist: a.artist, title: a.title });
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't start the download.");
      setAsked(false);
    }
  }

  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-2 px-3 py-2.5">
      <div className="min-w-0 flex-1 basis-56">
        <p className="text-sm leading-snug font-medium break-words">{a.title}</p>
        <p className="text-xs text-muted">
          {[a.artist, a.date, KIND[a.kind]].filter(Boolean).join(" · ")} ·{" "}
          <a href={a.url} target="_blank" rel="noreferrer" className="text-deep underline">Details<span className="sr-only"> of {a.title} on archive.org</span></a>
        </p>
        {error && <p role="alert" className="text-xs text-bad">{error}</p>}
      </div>
      {fetching ? (
        <span className="text-sm text-muted">Downloading</span>
      ) : asked ? (
        <span className="text-sm text-ok">Requested</span>
      ) : (
        <div className="flex gap-2">
          {a.formats.map((f) => (
            <button key={f} className="btn-ghost py-1" aria-label={`Download ${a.title} as ${FORMAT[f]}`} onClick={() => get(f)}>{FORMAT[f]}</button>
          ))}
        </div>
      )}
    </li>
  );
}

function FetchRow({ f }: { f: MusicFetch }) {
  const [error, setError] = useState("");
  const act = (p: Promise<void>) => p.then(() => setError(""), (e) => setError(e.message));
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-2 px-3 py-2.5 text-sm">
      <div className="min-w-0 flex-1 basis-56">
        <p className="leading-snug font-medium break-words">{f.title}</p>
        <p className="text-xs text-muted">{[f.artist, FORMAT[f.format]].filter(Boolean).join(" · ")}</p>
        {f.state === "failed" && <p className="text-xs text-bad">Not downloaded: {f.error}.</p>}
        {error && <p role="alert" className="text-xs text-bad">{error}</p>}
      </div>
      {f.state === "waiting" && <span className="text-muted">Waiting</span>}
      {f.state === "downloading" && (
        <span className="flex items-center gap-2 text-muted tabular-nums">
          <progress className="h-2 w-28 accent-[var(--hb-deep)]" value={f.size ? f.done : undefined} max={f.size || 1} aria-label={`Downloading ${f.title}`} />
          {f.size > 0 && `${Math.floor((100 * f.done) / f.size)}% of ${bytes(f.size)}`}
        </span>
      )}
      <span className="flex gap-2">
        {f.state === "failed" && <button className="btn-ghost py-1" onClick={() => act(api.fetchArchive(f))}>Try again</button>}
        <button className="btn-ghost py-1" onClick={() => act(api.cancelArchive(f.id))}>{f.state === "failed" ? "Dismiss" : "Cancel"}</button>
      </span>
    </li>
  );
}
