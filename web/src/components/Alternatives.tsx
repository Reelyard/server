import { useEffect, useState } from "react";
import { api, type Candidate, type Download } from "../api";
import { bytes, langName } from "../format";

// Alternatives suggests other releases for a download that stopped because
// nobody was sharing it. Using one removes the stopped download.
export default function Alternatives({ d }: { d: Download }) {
  const [list, setList] = useState<Candidate[] | null>(null);
  const [all, setAll] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let live = true;
    setList(null);
    setError("");
    api
      .alternatives(d.id)
      .then((l) => live && setList(l))
      .catch((e) => live && setError(e instanceof Error ? e.message : "Couldn't look for other releases."));
    return () => {
      live = false;
    };
  }, [d.id, attempt]);

  async function use(c: Candidate) {
    setBusy(true);
    setError("");
    try {
      await api.replaceDownload(d.id, c.key); // the live list then drops this row
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't switch to this release.");
      setBusy(false);
    }
  }

  const shown = all ? list : list?.slice(0, 1);
  return (
    <div className="flex flex-col gap-2 rounded-lg bg-bg px-3 py-2 text-xs text-muted">
      {error && (
        <p role="alert" className="text-bad">
          {error}{" "}
          {!list && <button className="text-deep underline" onClick={() => setAttempt((n) => n + 1)}>Try again</button>}
        </p>
      )}
      {!list && !error && <p>Looking for a release with seeders…</p>}
      {list?.length === 0 && (
        <p>
          No other release with seeders found.{" "}
          <button className="text-deep underline" onClick={() => setAttempt((n) => n + 1)}>Look again</button>
        </p>
      )}
      {shown && shown.length > 0 && (
        <>
          <p className="font-medium text-ink">Suggested instead</p>
          <ul className="flex flex-col gap-2">
            {shown.map((c) => (
              <li key={c.key} className="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-4">
                <div className="min-w-0 flex-1">
                  <p className="font-mono break-all text-ink">{c.stream.torrentName}</p>
                  <p className="tabular-nums">{details(c)}</p>
                </div>
                <button className="btn-primary shrink-0 self-start py-1 sm:self-auto" disabled={busy} title="Starts this release and removes the stopped download with its partial file" onClick={() => use(c)}>
                  Use this instead
                </button>
              </li>
            ))}
          </ul>
          {list && list.length > 1 && (
            <button className="self-start text-deep underline" aria-expanded={all} onClick={() => setAll(!all)}>
              {all ? "Show fewer" : `Show ${list.length - 1} more`}
            </button>
          )}
        </>
      )}
    </div>
  );
}

function details(c: Candidate) {
  const i = c.stream.info;
  return [
    `${c.stream.seeders} seeders`,
    i.resolution,
    i.source,
    c.stream.size ? bytes(c.stream.size) : "",
    i.languages?.map(langName).join("/"),
    i.seasonPack ? "season pack" : "",
    `via ${c.supplierName}`,
  ]
    .filter(Boolean)
    .join(" · ");
}
