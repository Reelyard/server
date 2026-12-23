import { useEffect, useState } from "react";
import { api, type Language, type MediaFile, type SubtitleChange, type SubtitleFile, type SubtitleOffer } from "../api";
import { langName } from "../format";

const LAST_LANG = "reelyard.subtitleLang";
const clock = (s: number) => [Math.floor(s / 3600), Math.floor(s / 60) % 60, s % 60].map((n) => String(n).padStart(2, "0")).join(":");
const inWords = (ms: number) => (ms === 0 ? "original timing" : `${Math.abs(ms) / 1000} s ${ms > 0 ? "later" : "earlier"} than originally`);

function Saved({ sub, busy, onMove, onDelete }: { sub: SubtitleFile; busy: boolean; onMove: (ms: number) => void; onDelete: () => void }) {
  const [sure, setSure] = useState(false);
  const name = langName(sub.lang);
  return (
    <li className="flex flex-wrap items-center gap-2 py-2">
      <div className="min-w-40 flex-1">
        <p className="text-sm font-medium">{name}</p>
        <p className="text-xs text-muted">{sub.source} · {inWords(sub.shiftMs)}</p>
      </div>
      <div className="flex flex-wrap gap-1" role="group" aria-label={`Timing of ${name}`}>
        {[-1000, -250, 250, 1000].map((d) => (
          <button key={d} className="btn-ghost px-2 py-1 text-xs tabular-nums" disabled={busy} onClick={() => onMove(sub.shiftMs + d)}
            aria-label={`${Math.abs(d) / 1000} seconds ${d > 0 ? "later" : "earlier"}`}>{d > 0 ? "+" : "−"}{Math.abs(d) / 1000} s</button>
        ))}
        {sub.shiftMs !== 0 && <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} onClick={() => onMove(0)}>Reset</button>}
      </div>
      {sure ? (
        <>
          <button className="btn-danger px-2 py-1 text-xs" disabled={busy} onClick={onDelete}>Delete {name}</button>
          <button className="btn-ghost px-2 py-1 text-xs" onClick={() => setSure(false)}>Keep</button>
        </>
      ) : <button className="btn-ghost px-2 py-1 text-xs" disabled={busy} onClick={() => setSure(true)}>Delete</button>}
    </li>
  );
}

// Subtitles changes the subtitles of one library file. The video isn't touched.
export default function Subtitles({ f, onChange }: { f: MediaFile; onChange: (f: MediaFile) => void }) {
  const [langs, setLangs] = useState<Language[]>([]);
  const [lang, setLang] = useState(() => localStorage.getItem(LAST_LANG) ?? "");
  const [offers, setOffers] = useState<SubtitleOffer[] | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [note, setNote] = useState("");

  async function run(what: string, change: () => Promise<SubtitleChange>, done: string) {
    setBusy(what);
    setError("");
    setNote("");
    try {
      const r = await change();
      onChange(r.file);
      setNote(done + (r.firstLine ? ` First line at ${clock(r.firstLine.at)}: “${r.firstLine.text}”` : ""));
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : "That didn't work.");
      return false;
    } finally {
      setBusy("");
    }
  }

  useEffect(() => {
    api.languages().then(setLangs).catch(() => {});
    // Also has Reelyard look inside files it imported before it kept this.
    api.subtitles(f.id).then((r) => onChange(r.file)).catch((e: Error) => setError(e.message));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [f.id]);

  const has = f.subtitles.find((s) => s.lang === lang);
  const replaces = has ? ` This replaces the ${langName(has.lang)} one ${has.source === "Uploaded" ? "you uploaded" : `from ${has.source}`}.` : "";

  async function search() {
    setBusy("search");
    setError("");
    setNote("");
    setOffers(null);
    try {
      setOffers(await api.subtitleOffers(f.id, lang));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't search.");
    } finally {
      setBusy("");
    }
  }
  async function use(o: SubtitleOffer) {
    if (await run(o.key, () => api.useSubtitle(f.id, o), `Saved ${langName(o.lang)}.`)) {
      setOffers((os) => os?.map((x) => ({ ...x, inUse: x.key === o.key || (x.inUse && x.lang !== o.lang) })) ?? null);
    }
  }

  return (
    <div className="flex flex-col gap-3 rounded-lg bg-bg p-3">
      {(f.subtitles.length > 0 || (f.subTracks?.length ?? 0) > 0) && (
        <ul className="divide-y divide-line">
          {f.subtitles.map((s) => (
            <Saved key={s.id} sub={s} busy={!!busy}
              onMove={(ms) => void run("move", () => api.moveSubtitle(f.id, s.id, ms), `${langName(s.lang)}: ${inWords(ms)}.`)}
              onDelete={() => void run("delete", () => api.deleteSubtitle(f.id, s.id), `Deleted ${langName(s.lang)}.`)} />
          ))}
          {f.subTracks?.map((t) => (
            <li key={t.stream} className="py-2">
              <p className="text-sm font-medium">{t.lang ? langName(t.lang) : "Unknown language"}{t.forced ? " (forced)" : t.hearingImpaired ? " (for the hard of hearing)" : ""}</p>
              <p className="text-xs text-muted">
                In the video{t.title ? ` · ${t.title}` : ""} · {t.text ? "shown in Reelyard's apps" : "pictures instead of text, so Reelyard's apps can't show it"}
              </p>
            </li>
          ))}
        </ul>
      )}

      <div className="flex flex-wrap items-end gap-2">
        <div>
          <label className="label" htmlFor={`sub-lang-${f.id}`}>Add subtitles in</label>
          <select id={`sub-lang-${f.id}`} className="input" value={lang} onChange={(e) => { setLang(e.target.value); setOffers(null); localStorage.setItem(LAST_LANG, e.target.value); }}>
            <option value="">Choose a language</option>
            {langs.map((l) => <option key={l.code} value={l.code}>{l.name}</option>)}
          </select>
        </div>
        <button className="btn-ghost" disabled={!lang || !!busy} onClick={() => void search()}>{busy === "search" ? "Searching…" : "Search suppliers"}</button>
        <label className={`btn-ghost cursor-pointer focus-within:outline-2 ${!lang || busy ? "pointer-events-none opacity-50" : ""}`}>
          {busy === "upload" ? "Uploading…" : "Upload a file"}
          <input type="file" accept=".srt,.vtt,text/vtt,application/x-subrip" className="sr-only" disabled={!lang || !!busy}
            onChange={(e) => {
              const file = e.target.files?.[0];
              e.target.value = "";
              if (file) void run("upload", () => api.uploadSubtitle(f.id, lang, file), `Saved ${file.name} as ${langName(lang)}.`);
            }} />
        </label>
      </div>
      {replaces && <p className="text-xs text-muted">There's one subtitle per language.{replaces}</p>}

      {offers && offers.length === 0 && <p className="text-sm text-muted">Your subtitle suppliers have nothing in {langName(lang)} for this.</p>}
      {offers && offers.length > 0 && (
        <div className="flex flex-col gap-1">
          <p className="text-xs text-muted">Suppliers don't say which release each one is timed for. If one is out of step, try the next.</p>
          <ol className="max-h-64 divide-y divide-line overflow-y-auto">
            {offers.map((o, i) => (
              <li key={o.key} className="flex items-center gap-2 py-1.5 text-sm">
                <span className="w-6 text-right tabular-nums text-muted">{i + 1}</span>
                <span className="min-w-0 flex-1 truncate">{langName(o.lang)} <span className="text-muted">· {o.supplier}{o.sourceId ? ` · ${o.sourceId}` : ""}</span></span>
                {o.inUse ? <span className="px-2 text-xs text-ok">In use</span>
                  : <button className="btn-ghost px-2 py-1 text-xs" disabled={!!busy} aria-label={`Use number ${i + 1}`} onClick={() => void use(o)}>{busy === o.key ? "Saving…" : "Use"}</button>}
              </li>
            ))}
          </ol>
        </div>
      )}
      {note && <p role="status" className="text-xs text-ok">{note}</p>}
      {error && <p role="alert" className="text-xs text-bad">{error}</p>}
    </div>
  );
}
