import { useEffect, useState } from "react";
import { Link } from "react-router";
import { api, type Download, type NetworkStatus } from "../api";
import { bytes, duration, rate } from "../format";
import { useDownloads } from "../useDownloads";
import Alternatives from "../components/Alternatives";
import { TabPanel, Tabs, useTab, type Tab } from "../components/Tabs";

const STATE: Record<Download["state"], { label: string; cls: string }> = {
  queued: { label: "Queued", cls: "bg-bg text-muted" },
  metadata: { label: "Finding peers", cls: "bg-deep-soft text-deep" },
  downloading: { label: "Downloading", cls: "bg-deep-soft text-deep" },
  paused: { label: "Paused", cls: "bg-bg text-muted" },
  seeding: { label: "Done · sharing", cls: "bg-ok-soft text-ok" },
  failed: { label: "Failed", cls: "bg-bad-soft text-bad" },
  done: { label: "Finished", cls: "bg-ok-soft text-ok" },
};

export function StateChip({ state }: { state: Download["state"] }) {
  const s = STATE[state];
  return <span className={`rounded-full px-2 py-0.5 text-xs whitespace-nowrap ${s.cls}`}>{s.label}</span>;
}

export function ProgressBar({ d }: { d: Download }) {
  const pct = Math.min(100, Math.round(d.progress * 1000) / 10);
  const color = d.state === "seeding" || d.state === "done" ? "bg-ok" : d.state === "failed" ? "bg-bad" : d.state === "paused" || d.state === "queued" ? "bg-muted" : "bg-deep";
  return (
    <div className="h-2 overflow-hidden rounded-full bg-bg" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${pct}%`}>
      <div className={`h-full ${color} transition-[width] duration-700`} style={{ width: `${pct}%` }} />
    </div>
  );
}

function titleLink(d: Download) {
  if (d.titleType === "music") return "/music";
  if (!d.titleType || !d.titleId) return null;
  const [imdb] = d.titleId.split(":");
  const ep = d.titleType === "series" ? `?ep=${encodeURIComponent(d.titleId)}&s=${d.titleId.split(":")[1] ?? ""}` : "";
  return `/title/${d.titleType}/${imdb}${ep}`;
}

function Row({ d }: { d: Download }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [removing, setRemoving] = useState(false);
  const [deleteData, setDeleteData] = useState(true);
  const link = titleLink(d);
  const running = d.state === "downloading" || d.state === "metadata" || d.state === "queued" || d.state === "seeding";

  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Something went wrong.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <li className="flex flex-col gap-2 px-4 py-3">
      <div className="flex flex-col gap-1 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            {link ? (
              <Link to={link} className="font-medium hover:underline">{d.titleName || d.name}</Link>
            ) : (
              <span className="font-medium">{d.titleName || d.name}</span>
            )}
            {d.titleId?.includes(":") && <span className="font-mono text-xs text-muted">{episodeOf(d.titleId)}</span>}
            <StateChip state={d.state} />
          </div>
          <p className="truncate font-mono text-xs text-muted" title={d.filePath || d.name}>{d.filePath ? d.filePath.split(/[\\/]/).slice(1).join("/") : d.name}</p>
        </div>
        <div className="flex shrink-0 gap-4 text-sm tabular-nums text-muted">
          <span title="Download speed">↓ {rate(d.downRate)}</span>
          <span title="Upload speed">↑ {rate(d.upRate)}</span>
          <span title="Connected peers (seeds)">{d.peers} peers{d.seeds ? ` (${d.seeds})` : ""}</span>
        </div>
      </div>
      <ProgressBar d={d} />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-muted tabular-nums">
        <span>{bytes(d.doneBytes)} of {d.size ? bytes(d.size) : "?"} · {Math.floor(d.progress * 100)}%</span>
        {d.state === "downloading" && <span>{d.eta >= 0 ? `${duration(d.eta)} left` : "waiting for speed"}</span>}
        {d.state === "queued" && <span title="Seeders when the release was found">{d.seeders > 0 ? `${d.seeders} seeders` : d.seeders === 0 ? "no seeders" : "seeders not known yet"}</span>}
        {(d.state === "seeding" || d.state === "done") && <span>Shared {bytes(d.uploaded)} · ratio {d.ratio.toFixed(2)}</span>}
        {d.state === "done" && <span>{d.dataRemoved ? "Download copy deleted; the library file stays" : "Stopped sharing; file kept in the download folder"}</span>}
        {d.error && <span className={d.error.startsWith("Paused: no peers") ? "" : "text-bad"}>{d.error}</span>}
        <ImportStatus d={d} />
        {error && <span role="alert" className="text-bad">{error}</span>}
        <span className="ml-auto flex items-center gap-2">
          {d.state === "done" ? null : running ? (
            <button className="btn-ghost py-1" disabled={busy} onClick={() => act(() => api.pauseDownload(d.id))}>{d.state === "seeding" ? "Stop sharing" : "Pause"}</button>
          ) : (
            <button className="btn-ghost py-1" disabled={busy} onClick={() => act(() => api.resumeDownload(d.id))}>{d.state === "failed" ? "Retry" : "Resume"}</button>
          )}
          {removing ? (
            <span className="flex flex-wrap items-center gap-2 text-ink">
              <label className="flex items-center gap-1.5">
                <input id={`del-data-${d.id}`} type="checkbox" checked={deleteData} onChange={(e) => setDeleteData(e.target.checked)} className="accent-[var(--hb-bad)]" />
                Delete the file too
              </label>
              <button className="btn-danger py-1" disabled={busy} onClick={() => act(() => api.removeDownload(d.id, deleteData))}>Remove</button>
              <button className="btn-ghost py-1" onClick={() => setRemoving(false)}>Keep</button>
            </span>
          ) : (
            <button className="btn-ghost py-1 text-bad" disabled={busy} onClick={() => setRemoving(true)}>Remove</button>
          )}
        </span>
      </div>
      {d.starved && d.titleId && <Alternatives d={d} />}
    </li>
  );
}

function ImportStatus({ d }: { d: Download }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const finished = d.state === "seeding" || d.state === "done" || (d.state === "paused" && d.size > 0 && d.doneBytes >= d.size);
  if (!finished) return null;

  async function again() {
    setBusy(true);
    setError("");
    try {
      await api.importDownload(d.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't start the import.");
    } finally {
      setBusy(false);
    }
  }

  const retry = (
    <button className="text-deep underline disabled:opacity-60" disabled={busy} onClick={again}>
      Import again
    </button>
  );
  switch (d.importState) {
    case "imported":
      // Songs whose names aren't clear wait on the Music page.
      if (d.titleType === "music") return <Link to="/music" className="text-ok underline">Sent to your music library</Link>;
      return <span className="text-ok">In your library</span>;
    case "importing":
      return <span>Moving to your library…</span>;
    case "failed":
      return (
        <span className="text-bad">
          Not imported: {d.importError} {retry} {error && <span role="alert">{error}</span>}
        </span>
      );
    case "skipped":
      return <span title={d.importError}>Not linked to a title, kept in the download folder</span>;
    default:
      return <span>Waiting to import {retry}</span>;
  }
}

function episodeOf(id: string) {
  const [, s, e] = id.split(":");
  return `S${s.padStart(2, "0")}E${e.padStart(2, "0")}`;
}

export default function Downloads() {
  const { downloads, error } = useDownloads();
  const active = downloads?.filter((d) => d.state === "downloading" || d.state === "metadata") ?? [];
  // In the order they start: most seeders first, then not known, then none.
  const rank = (d: Download) => (d.seeders > 0 ? d.seeders : d.seeders < 0 ? 0 : -1);
  const queue = (downloads?.filter((d) => d.state === "queued") ?? []).sort((a, b) => rank(b) - rank(a) || a.id - b.id);
  const paused = downloads?.filter((d) => d.state === "paused" || d.state === "failed") ?? [];
  const seeding = downloads?.filter((d) => d.state === "seeding") ?? [];
  const finished = downloads?.filter((d) => d.state === "done") ?? [];
  const tabs: Tab[] = [
    { id: "downloading", label: "Downloading", count: active.length },
    { id: "queue", label: "Queue", count: queue.length },
    { id: "paused", label: "Paused", count: paused.length },
    { id: "seeding", label: "Seeding", count: seeding.length },
    { id: "finished", label: "Finished", count: finished.length },
  ];
  const [tab, setTab] = useTab(tabs);
  const [net, setNet] = useState<NetworkStatus | null>(null);
  const [free, setFree] = useState(-1);
  useEffect(() => {
    const load = () => api.downloads().then((r) => (setNet(r.network), setFree(r.free))).catch(() => {});
    load();
    const t = window.setInterval(load, 15000);
    return () => window.clearInterval(t);
  }, []);
  const down = downloads?.reduce((a, d) => a + d.downRate, 0) ?? 0;
  const up = downloads?.reduce((a, d) => a + d.upRate, 0) ?? 0;
  const shown = tab === "seeding" ? seeding : tab === "finished" ? finished : tab === "queue" ? queue : tab === "paused" ? paused : active;
  const limits = (
    <Link to="/settings?tab=downloads" className="text-deep underline">
      Settings → Downloads
    </Link>
  );

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="eyebrow">Downloads</p>
          <h1 className="mt-1 text-2xl font-semibold tracking-tight">Downloads</h1>
        </div>
        <p className="text-sm tabular-nums text-muted">
          ↓ {rate(down)} · ↑ {rate(up)}
          {free >= 0 && ` · ${bytes(free)} free`}
          {net?.interface && net.ok && ` · via ${net.interface} (${net.address})`}
        </p>
      </header>
      {net && !net.ok && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{net.message}</p>}
      {error && <p role="alert" className="rounded-lg bg-bad-soft px-3 py-2 text-sm text-bad">{error}</p>}
      {!downloads && !error && <p className="text-muted">Loading…</p>}
      {downloads && downloads.length === 0 && (
        <div className="card border-dashed p-6 text-muted">
          Nothing here yet. Open a title from <Link to="/search" className="text-deep underline">Search</Link> and press Download on one of its streams, or add a torrent on the <Link to="/music" className="text-deep underline">Music</Link> page.
        </div>
      )}
      {downloads && downloads.length > 0 && (
        <>
          <Tabs tabs={tabs} current={tab} onChange={setTab} label="Downloads by state" />
          <TabPanel id={tab}>
            <div className="flex flex-col gap-2">
              {tab === "downloading" && <p className="text-sm text-muted">Downloading now.</p>}
              {tab === "paused" && (
                <p className="text-sm text-muted">
                  Paused by you or for having no peers, and failed downloads. Resume one to put it back in the queue. When nobody was
                  sharing a download, Reelyard suggests other releases to use instead.
                </p>
              )}
              {tab === "queue" && (
                <p className="text-sm text-muted">
                  Waiting for a free slot, in the order they'll start: most seeders first (as reported when the release was found), then unknown, then none. How many run
                  at once is set in {limits}. A download that has no peers for 10 minutes is paused so the next one can start; for tracked titles, Reelyard then looks for
                  another release.
                </p>
              )}
              {tab === "seeding" && (
                <p className="text-sm text-muted">
                  Finished and shared with other peers until the profile's ratio or time limit (or the one in {limits}). Once a file is in your library, its download copy is
                  deleted when sharing stops.
                </p>
              )}
              {tab === "finished" && <p className="text-sm text-muted">Done and no longer shared.</p>}
              {shown.length === 0 ? (
                <div className="card border-dashed p-6 text-sm text-muted">
                  {tab === "downloading"
                    ? "Nothing downloading right now."
                    : tab === "queue"
                      ? "Nothing waiting."
                      : tab === "paused"
                        ? "Nothing paused or failed."
                      : tab === "seeding"
                        ? "Nothing being shared right now."
                        : "Nothing finished yet."}
                </div>
              ) : (
                <ul className="card divide-y divide-line">{shown.map((d) => <Row key={d.id} d={d} />)}</ul>
              )}
            </div>
          </TabPanel>
        </>
      )}
    </div>
  );
}
