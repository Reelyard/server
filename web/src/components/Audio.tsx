import { useCallback, useEffect, useState } from "react";
import { api, type AudioTrack, type FileAudio, type MediaFile } from "../api";
import { bytes, langName } from "../format";

const LAYOUT: Record<number, string> = { 1: "mono", 2: "stereo", 6: "5.1", 8: "7.1" };
const nameOf = (t: AudioTrack) => (t.lang ? langName(t.lang) : "Unknown language");
const about = (t: AudioTrack) => [t.title, t.codec.toUpperCase(), LAYOUT[t.channels] ?? (t.channels ? `${t.channels} channels` : "")].filter(Boolean).join(" · ");

// Audio changes which audio tracks one library file has, and which plays first.
export default function Audio({ f, onChange }: { f: MediaFile; onChange: (f: MediaFile) => void }) {
  const [now, setNow] = useState<FileAudio | null>(null);
  const [first, setFirst] = useState(0);
  const [drop, setDrop] = useState<number[]>([]);
  const [sure, setSure] = useState(false);
  const [busy, setBusy] = useState(false);
  const [started, setStarted] = useState(""); // the file's version when a change began here
  const [note, setNote] = useState("");
  const [error, setError] = useState("");

  const version = now?.audio.version ?? "";
  const running = !!now?.job && now.job.state !== "failed";

  const show = useCallback((r: FileAudio) => {
    setNow(r);
    setError("");
  }, []);

  const load = useCallback(() => api.audio(f.id).then(show, (e: Error) => setError(e.message)), [f.id, show]);
  useEffect(() => { void load(); }, [load]);
  // Another file now: its tracks are chosen afresh.
  useEffect(() => { setFirst(0); setDrop([]); setSure(false); }, [version]);
  useEffect(() => {
    if (!running) return;
    const t = setInterval(() => void load(), 2000);
    return () => clearInterval(t);
  }, [running, load]);
  useEffect(() => {
    if (!now || running) return;
    if (started && version !== started) { setNote("Done. The library has the new version."); setStarted(""); }
    if (now.file.size !== f.size || now.file.method !== f.method) onChange(now.file);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [now, running, started]);

  async function run(call: () => Promise<FileAudio>) {
    setBusy(true);
    setNote("");
    try {
      show(await call());
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : "That didn't work.");
      return false;
    } finally {
      setBusy(false);
      setSure(false);
    }
  }

  if (!now) return <div className="rounded-lg bg-bg p-3 text-sm text-muted">{error ? <p role="alert" className="text-bad">{error}</p> : "Looking at the audio tracks…"}</div>;

  const { tracks, problem } = now.audio;
  const current = Math.max(0, tracks.findIndex((t) => t.default));
  const keep = [first, ...tracks.map((_, i) => i).filter((i) => i !== first && !drop.includes(i))];
  const reorders = first !== 0 || (!tracks[0]?.default && tracks.some((t, i) => i > 0 && t.default && !drop.includes(i)));
  const changed = drop.length > 0 || reorders;
  const locked = !!problem || running || busy;
  const removed = tracks.filter((_, i) => drop.includes(i)).map(nameOf).join(", ");
  const start = async () => { if (await run(() => api.changeAudio(f.id, version, keep))) setStarted(version); };

  return (
    <div className="flex flex-col gap-3 rounded-lg bg-bg p-3">
      {tracks.length > 0 ? (
        <ul className="divide-y divide-line">
          {tracks.map((t, i) => (
            <li key={i} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2">
              <div className="min-w-40 flex-1">
                <p className={`text-sm font-medium ${drop.includes(i) ? "text-muted line-through" : ""}`}>{nameOf(t)}</p>
                <p className="text-xs text-muted">{about(t)}{i === current ? " · plays first now" : ""}</p>
              </div>
              {tracks.length > 1 && (
                <>
                  <label className="flex items-center gap-1.5 text-xs">
                    <input type="radio" name={`first-${f.id}`} checked={first === i} disabled={locked || drop.includes(i)} aria-label={`Play track ${i + 1}, ${nameOf(t)}, first`}
                      onChange={() => { setFirst(i); setSure(false); setNote(""); }} />
                    Play first
                  </label>
                  <label className="flex items-center gap-1.5 text-xs">
                    <input type="checkbox" checked={drop.includes(i)} disabled={locked || first === i} aria-label={`Remove track ${i + 1}, ${nameOf(t)}`}
                      onChange={(e) => { setDrop(e.target.checked ? [...drop, i] : drop.filter((x) => x !== i)); setSure(false); setNote(""); }} />
                    Remove
                  </label>
                </>
              )}
            </li>
          ))}
        </ul>
      ) : !problem && <p className="text-sm text-muted">This video has no sound.</p>}

      {problem ? <p className="text-xs text-muted">{problem}</p>
        : tracks.length === 1 ? <p className="text-xs text-muted">There's only one audio track, so there's nothing to change.</p>
        : tracks.length > 1 && !running && (
          <>
            <p className="text-xs text-muted">
              Reelyard makes a new copy of the video without re-encoding it, checks it, then puts it in place of this one. That needs {bytes(f.size)} free for a while.
              If the download is still kept for sharing, it isn't changed, and both take up space until it's deleted.
            </p>
            {sure ? (
              <div className="flex flex-wrap items-center gap-2">
                <p className="text-sm">Remove {removed} for good? You'd have to download the video again to get {drop.length > 1 ? "them" : "it"} back.</p>
                <button className="btn-danger px-3 py-1 text-sm" disabled={busy} onClick={() => void start()}>Remove and save</button>
                <button className="btn-ghost px-3 py-1 text-sm" onClick={() => setSure(false)}>Cancel</button>
              </div>
            ) : (
              <button className="btn-ghost self-start" disabled={!changed || locked} onClick={() => (drop.length ? setSure(true) : void start())}>Save changes</button>
            )}
          </>
        )}

      {running && (
        <div className="flex flex-wrap items-center gap-3" role="status">
          <p className="text-sm">
            {now.job!.state === "queued" ? "Waiting for another video to finish…"
              : now.job!.state === "waiting" ? "The new copy is ready. It'll be put in place a couple of minutes after people stop watching this video."
              : `Making the new copy… ${now.job!.percent ?? 0}%`}
          </p>
          <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} onClick={() => { setStarted(""); void run(() => api.stopAudio(f.id)); }}>Stop</button>
        </div>
      )}
      {now.job?.state === "failed" && <p role="alert" className="text-xs text-bad">Couldn't change the audio, so the video is as it was: {now.job.error}</p>}
      {note && <p role="status" className="text-xs text-ok">{note}</p>}
      {error && <p role="alert" className="text-xs text-bad">{error}</p>}
    </div>
  );
}
