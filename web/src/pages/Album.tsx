import { useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import { api, type MusicAlbum, type MusicTrack } from "../api";
import { bytes, clock, duration } from "../format";
import { Icon } from "../components/PlayerBar";
import { player, songs, usePlayer } from "../player";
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
  const { queue, index, playing } = usePlayer();
  const [added, setAdded] = useState("");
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
  const current = queue[index]?.id;
  const list = songs(a, tracks);
  function add(some: typeof list, where: "next" | "end", what: string) {
    player.add(some, where);
    setAdded(where === "next" ? `${what} plays next.` : `Added ${what} to the queue.`);
  }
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
          {tracks.length > 0 && (
            <div className="mt-4 flex flex-wrap gap-2">
              <button className="btn-primary" onClick={() => player.playNow(list, 0, false)}><Icon name="play" className="h-4 w-4" />Play</button>
              <button className="btn-ghost" onClick={() => player.playNow(list, Math.floor(Math.random() * list.length), true)}><Icon name="shuffle" className="h-4 w-4" />Shuffle</button>
              {queue.length > 0 && <button className="btn-ghost" onClick={() => add(list, "next", a.title)}>Play next</button>}
              {queue.length > 0 && <button className="btn-ghost" onClick={() => add(list, "end", a.title)}>Add to queue</button>}
            </div>
          )}
          <p role="status" className="mt-2 text-sm text-ok empty:hidden">{added}</p>
        </div>
      </header>
      {discs.map((d) => (
        <section key={d} className="flex flex-col gap-2">
          {discs.length > 1 && <h2 className="font-semibold">Disc {d}</h2>}
          <ol className="card divide-y divide-line">
            {tracks.filter((t) => (t.disc || 1) === d).map((t) => (
              <li key={t.id} className={`flex items-center text-sm ${t.id === current ? "text-accent" : ""}`}>
                <button
                  aria-label={`${t.id === current && playing ? "Pause" : "Play"} ${t.title}`}
                  aria-current={t.id === current}
                  onClick={() => (t.id === current ? player.toggle() : player.playNow(list, tracks.indexOf(t)))}
                  className="group flex min-w-0 flex-1 items-center gap-3 py-2.5 pl-4 text-left hover:bg-bg focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
                >
                <span className="w-6 shrink-0 text-right text-muted tabular-nums">
                  {t.id === current ? <Icon name={playing ? "pause" : "play"} className="ml-auto h-4 w-4 text-accent" /> : (
                    <><span className="group-hover:hidden">{t.track || "–"}</span><Icon name="play" className="ml-auto hidden h-4 w-4 group-hover:block" /></>
                  )}
                </span>
                <span className="min-w-0 flex-1 break-words">
                  {t.title}
                  {t.artist !== a.artist && <span className="text-muted"> · {t.artist}</span>}
                </span>
                {formats.length > 1 && <span className="shrink-0 text-xs text-muted">{quality(t)}</span>}
                <span className="shrink-0 text-muted tabular-nums">{clock(t.durationSec)}</span>
                </button>
                <button
                  aria-label={`Add ${t.title} to the queue`} title="Add to queue"
                  onClick={() => add([list[tracks.indexOf(t)]], "end", t.title)}
                  className="mx-2 grid h-9 w-9 shrink-0 place-items-center rounded-full text-muted hover:bg-bg hover:text-ink focus-visible:outline-2 focus-visible:outline-accent"
                ><Icon name="add" className="h-4 w-4" /></button>
              </li>
            ))}
          </ol>
        </section>
      ))}
    </div>
  );
}
