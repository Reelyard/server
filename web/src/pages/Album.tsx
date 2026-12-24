import { useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import { api, type MusicAlbum, type MusicTrack } from "../api";
import { bytes, clock, duration } from "../format";
import { Cover, useMusicEvents } from "./Music";

const CODEC: Record<string, string> = { flac: "FLAC", mp3: "MP3", aac: "AAC", alac: "ALAC", opus: "Opus", vorbis: "Ogg Vorbis", ape: "Monkey's Audio", wavpack: "WavPack" };

// quality is "FLAC 24-bit / 96 kHz" or "MP3 320 kbps".
function quality(t: MusicTrack) {
  const name = CODEC[t.codec] ?? (t.codec.startsWith("pcm") ? "PCM" : t.codec.startsWith("wma") ? "WMA" : t.codec.toUpperCase());
  if (t.bitDepth) return `${name} ${t.bitDepth}-bit${t.sampleRate ? ` / ${t.sampleRate / 1000} kHz` : ""}`;
  return t.bitrate ? `${name} ${Math.round(t.bitrate / 1000)} kbps` : name;
}

export default function Album() {
  const { id } = useParams();
  const [data, setData] = useState<{ album: MusicAlbum; tracks: MusicTrack[] } | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    api.musicAlbum(Number(id)).then((r) => (setData(r), setError(""))).catch((e) => setError(e.message));
  }, [id]);
  useEffect(load, [load]);
  useMusicEvents(load);

  const back = <Link to="/music" className="text-sm text-deep hover:underline">← Music library</Link>;
  if (error) return <div className="flex flex-col gap-4">{back}<p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p></div>;
  if (!data) return <p className="text-muted">Loading…</p>;
  const { album: a, tracks } = data;
  const formats = [...new Set(tracks.map(quality))];
  const discs = [...new Set(tracks.map((t) => t.disc || 1))];

  return (
    <div className="flex flex-col gap-6">
      {back}
      <header className="flex flex-col gap-5 sm:flex-row sm:items-end">
        <div className="w-44 shrink-0"><Cover album={a} /></div>
        <div className="min-w-0">
          <p className="eyebrow">Album{a.year ? ` · ${a.year}` : ""}</p>
          <h1 className="mt-1 text-2xl font-semibold tracking-tight break-words">{a.title}</h1>
          <p className="mt-1">{a.artist}</p>
          <p className="mt-2 text-sm text-muted">
            {a.tracks} {a.tracks === 1 ? "song" : "songs"} · {duration(a.durationSec)} · {bytes(a.size)}
            {formats.length === 1 ? ` · ${formats[0]}` : ""}
          </p>
          <p className="mt-1 font-mono text-xs break-all text-muted">{a.dir}</p>
        </div>
      </header>
      {discs.map((d) => (
        <section key={d} className="flex flex-col gap-2">
          {discs.length > 1 && <h2 className="font-semibold">Disc {d}</h2>}
          <ol className="card divide-y divide-line">
            {tracks.filter((t) => (t.disc || 1) === d).map((t) => (
              <li key={t.id} className="flex items-baseline gap-3 px-4 py-2.5 text-sm">
                <span className="w-6 shrink-0 text-right text-muted tabular-nums">{t.track || "–"}</span>
                <span className="min-w-0 flex-1 break-words">
                  {t.title}
                  {t.artist !== a.artist && <span className="text-muted"> · {t.artist}</span>}
                </span>
                {formats.length > 1 && <span className="shrink-0 text-xs text-muted">{quality(t)}</span>}
                <span className="shrink-0 text-muted tabular-nums">{clock(t.durationSec)}</span>
              </li>
            ))}
          </ol>
        </section>
      ))}
    </div>
  );
}
