import { useEffect, useRef, useState } from "react";
import { api, type LibraryCheck, type MatchRow, type MatchRun } from "../api";
import { episodeCode, langName } from "../format";
import { Bar, Titles, count } from "../pages/Check";

const subtitles = (n: number) => count(n, "subtitle");
const repairable = (r: MatchRow) => r.state === "move" || r.state === "remove" || r.state === "retime";

function code(id = "") {
  const [, s, e] = id.split(":");
  return s && e ? episodeCode(Number(s), Number(e)) : "another video";
}

function about(r: MatchRow) {
  const l = langName(r.lang);
  switch (r.state) {
    case "move": return `${l} belongs to ${code(r.to)} · will be moved there`;
    case "remove": return r.known ? `${l} belongs to ${code(r.to)}, which has it already · will be removed` : `${l} is for another video · will be removed`;
    case "retime": return `${l} is out of step · its timing will be fixed`;
    case "own": return `${l} looks like another video's, but you added or moved it yourself`;
    case "short": return `${l} stops long before the video ends`;
    default: return `${l} can't be told: it differs too much from the one in the video`;
  }
}

// Match compares the saved subtitles with the ones inside the videos, and repairs those that don't fit.
export default function Match({ match, busy, searching, audio, run }: {
  match: MatchRun; busy: boolean; searching: boolean; audio: string; run: (call: () => Promise<LibraryCheck>) => Promise<void>;
}) {
  const [sure, setSure] = useState(false);
  const ask = useRef<HTMLDivElement>(null);
  useEffect(() => { if (sure) ask.current?.focus(); }, [sure]);

  const fix = match.rows.filter(repairable);
  const other = match.rows.filter((r) => !repairable(r));
  const n = (s: MatchRow["state"]) => fix.filter((r) => r.state === s).length;
  const compared = !match.running && match.total > 0;
  const what = [
    n("move") > 0 && `move ${n("move")} to the right episode`,
    n("retime") > 0 && `fix the timing of ${n("retime")}`,
    n("remove") > 0 && `remove ${n("remove")} that no video here needs`,
  ].filter(Boolean).join(", ");

  return (
    <>
      <p className="text-xs text-muted">
        Suppliers don't always number episodes the same way, so a subtitle can turn out to be another episode's. Reelyard compares when people talk in it with the subtitles inside the video.
      </p>
      {match.running ? (
        <div className="flex flex-col gap-2" role="status">
          <p className="text-sm">Comparing subtitles… {match.done} of {count(match.total, "video")}{match.title ? ` · ${match.title}` : ""}</p>
          <Bar done={match.done} total={match.total} label="Videos compared" />
          <p className="text-xs text-muted">The first time, each video is read completely, which can take a while. You can leave this page.</p>
          <button className="btn-ghost self-start" disabled={busy} onClick={() => void run(() => api.match("DELETE", audio))}>Stop</button>
        </div>
      ) : (
        <>
          {compared && (
            <p role="status" className="text-sm">
              {match.stopped ? "Stopped before the end. " : ""}
              {subtitles(match.right)} {match.right === 1 ? "fits" : "fit"}{fix.length > 0 ? `, ${fix.length} can be repaired` : ""}
              {match.blind > 0 ? `, and ${match.blind} couldn't be compared because ${match.blind === 1 ? "its video has" : "their videos have"} no text subtitles inside` : ""}
              {match.failed > 0 ? `. ${subtitles(match.failed)} couldn't be read` : ""}.
            </p>
          )}
          {match.error && <p role="alert" className="text-sm text-bad">{match.error}</p>}
          {sure && fix.length > 0 ? (
            <div ref={ask} tabIndex={-1} className="flex flex-col gap-2 rounded-lg bg-bg p-3 text-sm">
              <p>Repair {subtitles(fix.length)}? Reelyard will {what}. Subtitles you added yourself aren't touched.</p>
              <div className="flex gap-2">
                <button className="btn-primary" disabled={busy} onClick={() => { setSure(false); void run(() => api.repairSubtitles(fix.map((r) => r.id), audio)); }}>Repair {subtitles(fix.length)}</button>
                <button className="btn-ghost" onClick={() => setSure(false)}>Cancel</button>
              </div>
            </div>
          ) : (
            <div className="flex flex-wrap gap-2">
              {fix.length > 0 && <button className="btn-primary" disabled={busy || searching} onClick={() => setSure(true)}>Repair {subtitles(fix.length)}</button>}
              <button className={fix.length > 0 ? "btn-ghost" : "btn-primary"} disabled={busy} onClick={() => void run(() => api.match("POST", audio))}>
                {compared ? "Compare again" : "Compare subtitles with the videos"}
              </button>
            </div>
          )}
          {fix.length > 0 && <Titles rows={fix} about={about} />}
          {other.length > 0 && (
            <>
              <h3 className="mt-2 text-sm font-semibold">For you to look at</h3>
              <p className="text-xs text-muted">Reelyard leaves these alone. Open the title to choose another subtitle or delete one.</p>
              <Titles rows={other} about={about} />
            </>
          )}
        </>
      )}
    </>
  );
}
