import { useState } from "react";
import { Link } from "react-router";
import { api, type CheckRow, type LibraryCheck, type ReleaseRun } from "../api";
import { bytes, langName } from "../format";
import { Bar, count, fileName, groups, named } from "../pages/Check";

const videos = (n: number) => count(n, "video");

function progress(r: NonNullable<CheckRow["replace"]>) {
  switch (r.state) {
    case "queued": return "Waiting to download";
    case "paused": return `Paused at ${r.percent ?? 0}%`;
    case "downloading": return `Downloading… ${r.percent ?? 0}%`;
    case "waiting": return "Downloaded. It'll take the old file's place once nobody is watching";
    case "importing": return "Checking it and putting it in place…";
    case "failed": return "Not replaced";
  }
}

// Replace lists the videos without the wanted language, finds other releases
// of them, and downloads the ones the user ticks.
export default function Replace({ rows, search, busy, audio, run }: { rows: CheckRow[]; search: ReleaseRun; busy: boolean; audio: string; run: (call: () => Promise<LibraryCheck>) => Promise<void> }) {
  const [off, setOff] = useState<Record<number, boolean>>({}); // ticked by hand, or not
  const [cancel, setCancel] = useState(0);
  // Smaller pictures aren't ticked by themselves.
  const ticked = (r: CheckRow) => !!r.release && (off[r.id] ?? !r.release.lower);
  const open = rows.filter((r) => r.noAudio && (!r.replace || r.replace.state === "failed"));
  const offers = rows.filter((r) => r.release);
  const chosen = offers.filter(ticked);
  const size = chosen.reduce((n, r) => n + (r.release!.pack ? 0 : r.release!.size ?? 0), 0);
  const inexact = chosen.some((r) => r.release!.pack || !r.release!.size);
  const unsearched = open.filter((r) => !r.release && !r.releaseNote);
  const look = unsearched.length > 0 ? unsearched : open;

  return (
    <>
      <p className="text-xs text-muted">
        {videos(rows.length)}. Reelyard can look for other releases that have it, and download the ones you pick. The old file stays until the new one is complete and its audio has been checked.
      </p>
      {search.running ? (
        <div className="flex flex-col gap-2" role="status">
          <p className="text-sm">Looking for releases… {search.done} of {search.total}{search.title ? ` · ${search.title}` : ""}</p>
          <Bar done={search.done} total={search.total} label="Videos searched for" />
          <button className="btn-ghost self-start" disabled={busy} onClick={() => void run(() => api.stopMany("releases", audio))}>Stop</button>
        </div>
      ) : (
        <>
          {search.error && <p role="alert" className="text-sm text-bad">{search.error}</p>}
          <div className="flex flex-wrap items-center gap-2">
            {chosen.length > 0 && (
              <button className="btn-primary" disabled={busy} onClick={() => void run(() => api.fixMany("replace", chosen.map((r) => r.id), audio))}>
                Download {count(chosen.length, "release")}{size > 0 ? ` (${inexact ? "over " : ""}${bytes(size)})` : ""}
              </button>
            )}
            {open.length > 0 && (
              <button className={chosen.length > 0 ? "btn-ghost" : "btn-primary"} disabled={busy} onClick={() => void run(() => api.fixMany("releases", look.map((r) => r.id), audio))}>
                Look for releases {unsearched.length === 0 ? "again" : `for ${videos(look.length)}`}
              </button>
            )}
          </div>
        </>
      )}
      <ul className="divide-y divide-line border-t border-line">
        {groups(rows).map((g) => (
          <li key={g.id} className="flex flex-col gap-1 py-2 text-sm">
            <Link to={`/title/${g.type}/${g.id}`} className="self-start font-medium hover:underline">{g.name}</Link>
            <ul className="flex flex-col gap-2">
              {g.rows.map((r) => (
                <li key={r.id} className="flex flex-wrap items-start gap-x-3 gap-y-1 text-xs text-muted">
                  {g.type === "series" && <span className="font-mono">{fileName(r)}</span>}
                  <div className="flex min-w-0 flex-1 basis-60 flex-col gap-0.5">
                    <p>
                      {r.noAudio && `${r.unsure ? "Maybe no" : "No"} ${langName(r.noAudio)} · has ${r.audio.map(named).join(", ")}`}
                      {r.resolution ? ` · ${r.resolution}` : ""}
                    </p>
                    {r.replace && (
                      <>
                        <p className={r.replace.state === "failed" ? "text-bad" : "text-ink"}>{progress(r.replace)}{r.replace.error ? `: ${r.replace.error}` : ""}</p>
                        <p className="font-mono break-all">{r.replace.name}</p>
                      </>
                    )}
                    {r.release && (
                      <label className="flex items-start gap-2 text-ink">
                        <input type="checkbox" className="mt-0.5 accent-[var(--hb-deep)]" checked={ticked(r)} disabled={busy || search.running} aria-label={`Download ${r.release.name}`}
                          onChange={(e) => setOff({ ...off, [r.id]: e.target.checked })} />
                        <span>
                          <span className="font-mono break-all">{r.release.name}</span>
                          <span className="block text-muted">
                            {[r.release.resolution, r.release.size ? `${bytes(r.release.size)}${r.release.pack ? " for the whole season; only this episode is downloaded" : ""}` : "size not known", r.release.seeders >= 0 ? count(r.release.seeders, "seeder") : ""].filter(Boolean).join(" · ")}
                          </span>
                          {r.release.lower && <span className="block text-bad">Lower picture quality than the file you have</span>}
                        </span>
                      </label>
                    )}
                    {r.releaseNote && <p>{r.releaseNote[0].toUpperCase() + r.releaseNote.slice(1)}</p>}
                  </div>
                  {r.replace && r.replace.state !== "importing" && (cancel === r.id && r.replace.state !== "failed" ? (
                    <span className="flex items-center gap-2 text-ink">
                      Delete what was downloaded?
                      <button className="btn-danger px-2 py-1 text-xs" disabled={busy} onClick={() => { setCancel(0); void run(() => api.cancelReplacement(r.id, audio)); }}>Cancel download</button>
                      <button className="btn-ghost px-2 py-1 text-xs" onClick={() => setCancel(0)}>Keep</button>
                    </span>
                  ) : (
                    <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} aria-label={`${r.replace.state === "failed" ? "Dismiss" : "Cancel"} ${r.replace.name}`}
                      onClick={() => (r.replace!.state === "failed" ? void run(() => api.cancelReplacement(r.id, audio)) : setCancel(r.id))}>
                      {r.replace.state === "failed" ? "Dismiss" : "Cancel"}
                    </button>
                  ))}
                </li>
              ))}
            </ul>
          </li>
        ))}
      </ul>
    </>
  );
}
