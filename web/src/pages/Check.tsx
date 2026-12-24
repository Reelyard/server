import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { api, type CheckRow, type Language, type LibraryCheck } from "../api";
import Match from "../components/Match";
import Replace from "../components/Replace";
import { bytes, episodeCode, langName } from "../format";

const AUDIO_KEY = "reelyard:check-audio";
export const count = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;
const videos = (n: number) => count(n, "video");
export const named = (l: string) => (l ? langName(l) : "a track that doesn't name its language");
const running = (r: CheckRow) => !!r.job && r.job.state !== "failed";

type Row = { titleId: string; titleType: string; titleName: string; path: string };
export type Group<R extends Row = CheckRow> = { id: string; type: string; name: string; rows: R[] };

// groups puts a series' episodes together, in order.
export function groups<R extends Row>(rows: R[]): Group<R>[] {
  const by = new Map<string, Group<R>>();
  for (const r of rows) {
    const id = r.titleId.split(":")[0];
    const g = by.get(id) ?? { id, type: r.titleType, name: r.titleName.replace(/\s+S\d+E\d+.*$/, ""), rows: [] };
    g.rows.push(r);
    by.set(id, g);
  }
  const place = (r: Row) => { const [, s = 0, e = 0] = r.titleId.split(":").map(Number); return s * 10000 + e; };
  for (const g of by.values()) g.rows.sort((a, b) => place(a) - place(b));
  return [...by.values()].sort((a, b) => a.name.localeCompare(b.name));
}

export function fileName(r: Row) {
  const [, s, e] = r.titleId.split(":");
  return s && e ? episodeCode(Number(s), Number(e)) : r.path.split("/").pop();
}

// Titles lists the titles behind a finding; a series opens to its episodes.
export function Titles<R extends Row & { id: number }>({ rows, about, action }: { rows: R[]; about: (r: R) => ReactNode; action?: (g: Group<R>) => ReactNode }) {
  return (
    <ul className="divide-y divide-line border-t border-line">
      {groups(rows).map((g) => (
        <li key={g.id} className="flex flex-wrap items-start gap-x-4 gap-y-1 py-2 text-sm">
          <div className="min-w-0 flex-1 basis-60">
            <Link to={`/title/${g.type}/${g.id}`} className="font-medium hover:underline">{g.name}</Link>
            {g.rows.length === 1 && g.type === "movie" ? (
              <p className="text-xs text-muted">{about(g.rows[0])}</p>
            ) : (
              <details className="text-xs text-muted">
                <summary className="cursor-pointer">{count(g.rows.length, g.type === "series" ? "episode" : "file")}</summary>
                <ul className="mt-1 flex flex-col gap-0.5">
                  {g.rows.map((r) => <li key={r.id}><span className="mr-2 font-mono">{fileName(r)}</span>{about(r)}</li>)}
                </ul>
              </details>
            )}
          </div>
          {action?.(g)}
        </li>
      ))}
    </ul>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="card flex flex-col gap-3 p-5">
      <h2 className="font-semibold">{title}</h2>
      {children}
    </section>
  );
}

export function Bar({ done, total, label }: { done: number; total: number; label: string }) {
  return <progress className="h-2 w-full accent-[var(--hb-deep)]" value={done} max={Math.max(1, total)} aria-label={label} />;
}

// Check shows what the whole library lacks in subtitles and audio, and fixes many files at once.
export default function Check() {
  const [now, setNow] = useState<LibraryCheck | null>(null);
  const [audio, setAudio] = useState(() => localStorage.getItem(AUDIO_KEY) ?? "");
  const [all, setAll] = useState<Language[]>([]);
  const [busy, setBusy] = useState(false);
  const [sure, setSure] = useState<number[] | null>(null); // files about to be rewritten
  const [error, setError] = useState("");
  const ask = useRef<HTMLDivElement>(null);
  // The question is above the list it may have been asked from.
  useEffect(() => { if (sure) ask.current?.focus(); }, [sure]);

  useEffect(() => { api.languages().then(setAll).catch(() => {}); }, []);

  const run = useCallback(async (call: () => Promise<LibraryCheck>) => {
    setBusy(true);
    try {
      setNow(await call());
      setError("");
    } catch (e) {
      setError(e instanceof Error ? e.message : "That didn't work.");
    } finally {
      setBusy(false);
    }
  }, []);

  // Opening the page looks for changes; unchanged files aren't read again.
  useEffect(() => { void run(() => api.check("POST", localStorage.getItem(AUDIO_KEY) ?? "")); }, [run]);

  const rows = useMemo(() => now?.rows ?? [], [now]);
  const jobs = rows.filter(running);
  const replacing = rows.some((r) => r.replace && r.replace.state !== "failed");
  const active = !!now && (now.scan.running || now.subtitles.running || now.releases.running || now.match.running || jobs.length > 0 || replacing);
  useEffect(() => {
    if (!active) return;
    let live = true;
    const t = setInterval(() => {
      api.check("GET", audio).then((r) => { if (live) setNow(r); }, () => {});
    }, 2000);
    return () => { live = false; clearInterval(t); };
  }, [active, audio]);

  function choose(l: string) {
    setAudio(l);
    setSure(null);
    localStorage.setItem(AUDIO_KEY, l);
    void run(() => api.check("GET", l));
  }

  const subs = rows.filter((r) => r.subtitles.length > 0);
  const order = rows.filter((r) => r.playFirst && (!r.problem || r.job));
  const todo = order.filter((r) => !running(r));
  const lacking = rows.filter((r) => r.noAudio || r.replace);
  const problems = rows.filter((r) => r.problem && !r.job);
  const failed = order.filter((r) => r.job?.state === "failed");
  const search = now?.subtitles;
  const current = jobs.find((r) => r.job!.state === "copying" || r.job!.state === "waiting");
  const ids = (r: CheckRow[]) => r.map((x) => x.id);
  const chosen = order.filter((r) => sure?.includes(r.id));
  const extra = chosen.filter((r) => r.shared).reduce((n, r) => n + r.size, 0);
  const largest = Math.max(0, ...chosen.map((r) => r.size));

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="eyebrow">Library check</p>
          <h1 className="mt-1 text-2xl font-semibold tracking-tight">Missing subtitles and audio</h1>
          <p className="mt-1 text-muted">Find what your library lacks in your languages, and fix many videos at once.</p>
        </div>
        <button className="btn-ghost" disabled={busy || !now || now.scan.running} onClick={() => void run(() => api.check("POST", audio))}>Check again</button>
      </header>
      {error && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p>}
      {!now && !error && <p className="text-muted">Loading…</p>}
      {now?.scan.running && (
        <div className="card flex flex-col gap-2 p-4" role="status">
          <p className="text-sm">Looking at your videos… {now.scan.done} of {now.scan.total}</p>
          <Bar done={now.scan.done} total={now.scan.total} label="Videos looked at" />
        </div>
      )}
      {now && now.files === 0 && <div className="card border-dashed p-6 text-muted">Your library is empty, so there's nothing to check yet.</div>}

      {now && now.files > 0 && (
        <>
          <Section title="Subtitles">
            {subs.length === 0 ? (
              <p className="text-sm text-muted">{now.scan.running ? "Nothing missing so far." : "No video lacks subtitles in the languages you chose."}</p>
            ) : (
              <p className="text-sm">{videos(subs.length)} {subs.length === 1 ? "has" : "have"} no subtitles in one of your languages.</p>
            )}
            {search?.running ? (
              <div className="flex flex-col gap-2" role="status">
                <p className="text-sm">Looking for subtitles… {search.done} of {search.total}{search.title ? ` · ${search.title}` : ""}</p>
                <Bar done={search.done} total={search.total} label="Videos searched for" />
                <button className="btn-ghost self-start" disabled={busy} onClick={() => void run(() => api.stopMany("subtitles", audio))}>Stop</button>
              </div>
            ) : (
              <>
                {!!search?.total && (
                  <p role="status" className="text-sm text-muted">
                    {search.stopped ? "Stopped. " : ""}Last search: found some for {search.saved} of {videos(search.done)}
                    {search.none > 0 ? `, none for ${search.none}` : ""}{search.failed > 0 ? `, couldn't get them for ${search.failed}` : ""}.
                  </p>
                )}
                {search?.error && <p role="alert" className="text-sm text-bad">{search.error}</p>}
                {subs.length > 0 && (now.canSearch ? (
                  <button className="btn-primary self-start" disabled={busy || now.scan.running} onClick={() => void run(() => api.fixMany("subtitles", ids(subs), audio))}>
                    Find subtitles for {videos(subs.length)}
                  </button>
                ) : (
                  <p className="text-sm">To find them, add a supplier that gives subtitles, such as OpenSubtitles, under <Link to="/suppliers" className="text-deep underline">Suppliers</Link>.</p>
                ))}
              </>
            )}
            {subs.length > 0 && (
              <Titles rows={subs} about={(r) => `No ${r.subtitles.map(langName).join(" or ")}${r.lastSearch === "none" ? " · none found last time" : r.lastSearch === "failed" ? " · couldn't be fetched last time" : ""}`}
                action={(g) => !search?.running && now.canSearch && (
                  <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} aria-label={`Find subtitles for ${g.name}`} onClick={() => void run(() => api.fixMany("subtitles", ids(g.rows), audio))}>Find</button>
                )} />
            )}
          </Section>

          <Section title="Subtitles of the wrong episode">
            <Match match={now.match} busy={busy || now.scan.running} searching={now.subtitles.running} audio={audio} run={run} />
          </Section>

          <Section title="Audio language">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <label htmlFor="check-audio">For titles whose quality profile has no audio language, use</label>
              <select id="check-audio" className="input w-auto" value={audio} disabled={busy} onChange={(e) => choose(e.target.value)}>
                <option value="">none (skip them)</option>
                {all.map((l) => <option key={l.code} value={l.code}>{l.name}</option>)}
              </select>
            </div>
            {now.noAudioLang > 0 && <p className="text-xs text-muted">{videos(now.noAudioLang)} skipped: choose a language above to check {now.noAudioLang === 1 ? "it" : "them"} too.</p>}

            <h3 className="mt-2 text-sm font-semibold">Has your language, but starts in another</h3>
            {order.length === 0 ? <p className="text-sm text-muted">None.</p> : (
              <p className="text-xs text-muted">
                Reelyard makes a new copy of each video with your language first, checks it, and puts it in place of the old one once nobody is watching. Nothing is re-encoded and no track is removed.
              </p>
            )}
            {jobs.length > 0 && (
              <div className="flex flex-col gap-2" role="status">
                <p className="text-sm">
                  {videos(jobs.length)} to go.{" "}
                  {current && (current.job!.state === "copying" ? `Copying ${current.titleName}… ${current.job!.percent ?? 0}%` : `${current.titleName} is ready, and waits until nobody is watching it.`)}
                </p>
                <button className="btn-ghost self-start" disabled={busy} onClick={() => void run(() => api.stopMany("audio", audio))}>Stop</button>
              </div>
            )}
            {failed.length > 0 && <p role="alert" className="text-sm text-bad">{videos(failed.length)} couldn't be changed, and {failed.length === 1 ? "is" : "are"} as before. The reason is in the list.</p>}
            {sure && chosen.length > 0 ? (
              <div ref={ask} tabIndex={-1} className="flex flex-col gap-2 rounded-lg bg-bg p-3 text-sm">
                <p>
                  Change {videos(chosen.length)}? They're done one at a time, and each needs room for a second copy meanwhile: up to {bytes(largest)}.
                  {extra > 0 && <> <b>{videos(chosen.filter((r) => r.shared).length)} {chosen.filter((r) => r.shared).length === 1 ? "is" : "are"} still kept for sharing</b>, so together they'll take {bytes(extra)} more until those downloads are deleted.</>}
                </p>
                <div className="flex gap-2">
                  <button className="btn-primary" disabled={busy} onClick={() => { setSure(null); void run(() => api.fixMany("audio", ids(chosen), audio)); }}>Change {videos(chosen.length)}</button>
                  <button className="btn-ghost" onClick={() => setSure(null)}>Cancel</button>
                </div>
              </div>
            ) : todo.length > 0 && (
              <button className="btn-primary self-start" disabled={busy || now.scan.running} onClick={() => setSure(ids(todo))}>Put your language first in {videos(todo.length)}</button>
            )}
            {order.length > 0 && (
              <Titles rows={order} about={(r) => <>
                {langName(r.playFirst!)} should play first · has {r.audio.map(named).join(", ")}
                {r.job?.state === "failed" ? <span className="text-bad"> · {r.job.error}</span> : running(r) ? " · in the queue" : ""}
              </>}
                action={(g) => g.rows.some((r) => !running(r)) && (
                  <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} aria-label={`Change ${g.name}`} onClick={() => setSure(ids(g.rows.filter((r) => !running(r))))}>Change</button>
                )} />
            )}

            <h3 className="mt-2 text-sm font-semibold">Doesn't have your language</h3>
            {lacking.length === 0 ? <p className="text-sm text-muted">None.</p> : (
              <Replace rows={lacking} search={now.releases} busy={busy || now.scan.running} audio={audio} run={run} />
            )}
          </Section>

          {problems.length > 0 && (
            <Section title="Couldn't be checked or changed">
              <Titles rows={problems} about={(r) => r.problem} />
            </Section>
          )}
        </>
      )}
    </div>
  );
}
