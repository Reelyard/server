import { useEffect, useReducer, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { clock } from "../format";
import { player, usePlayer } from "../player";
import { Cover } from "../pages/Music";

const PATHS = {
  play: "M7 4.5v15l12.5-7.5z",
  pause: "M6.5 4.5h4v15h-4zM13.5 4.5h4v15h-4z",
  next: "M5 5v14l10-7zM16.5 5H19v14h-2.5z",
  previous: "M19 5v14L9 12zM5 5h2.5v14H5z",
};
const LINES = {
  shuffle: "M3 7h3.5c5 0 6 10 11 10H21M3 17h3.5c1.6 0 2.8-1 3.8-2.4M13.7 9.4C14.7 8 15.9 7 17.5 7H21M18.5 4.5 21 7l-2.5 2.5M18.5 14.5 21 17l-2.5 2.5",
  repeat: "M4 11V9.5A2.5 2.5 0 0 1 6.5 7H20M17.5 4.5 20 7l-2.5 2.5M20 13v1.5a2.5 2.5 0 0 1-2.5 2.5H4M6.5 14.5 4 17l2.5 2.5",
  queue: "M4 6h16M4 11h16M4 16h9",
  add: "M4 6h16M4 11h10M4 16h7M17 12.5v7M13.5 16h7",
  close: "M6 6l12 12M18 6 6 18",
  volume: "M4 9.5v5h3.5L12 18.5v-13L7.5 9.5zM15.5 9a4 4 0 0 1 0 6M18 6.5a8 8 0 0 1 0 11",
  muted: "M4 9.5v5h3.5L12 18.5v-13L7.5 9.5zM16 9.5l5 5M21 9.5l-5 5",
};

export function Icon({ name, className = "h-5 w-5" }: { name: keyof typeof PATHS | keyof typeof LINES; className?: string }) {
  return (
    <svg viewBox="0 0 24 24" className={className} aria-hidden="true">
      {name in PATHS
        ? <path d={PATHS[name as keyof typeof PATHS]} fill="currentColor" />
        : <path d={LINES[name as keyof typeof LINES]} fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />}
    </svg>
  );
}

function Button({ label, on, onClick, className = "", children }: { label: string; on?: boolean; onClick: () => void; className?: string; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      aria-pressed={on}
      onClick={onClick}
      className={`relative grid h-10 w-10 shrink-0 place-items-center rounded-full transition-colors hover:bg-bg focus-visible:outline-2 focus-visible:outline-accent ${on ? "text-accent" : "text-ink"} ${className}`}
    >
      {children}
    </button>
  );
}

function Seek() {
  const [, tick] = useReducer((n: number) => n + 1, 0);
  const [drag, setDrag] = useState<number | null>(null);
  useEffect(() => player.onTime(tick), []);
  const max = Math.max(1, Math.floor(player.duration));
  const at = Math.min(max, drag ?? Math.floor(player.position));
  function done() {
    if (drag !== null) player.seek(drag);
    setDrag(null);
  }
  return (
    <div className="flex w-full items-center gap-2 text-xs text-muted tabular-nums">
      <span className="w-10 text-right">{clock(at)}</span>
      <input
        type="range" aria-label="Position in the song" aria-valuetext={`${clock(at)} of ${clock(max)}`} min={0} max={max} step={1} value={at}
        onChange={(e) => setDrag(Number(e.target.value))} onPointerUp={done} onKeyUp={done} onBlur={done}
        className="h-5 min-w-0 flex-1 accent-[var(--hb-deep)]"
      />
      <span className="w-10">{clock(max)}</span>
    </div>
  );
}

function PlayPause({ className = "h-11 w-11" }: { className?: string }) {
  const { playing, loading } = usePlayer();
  return (
    <button
      type="button" aria-label={playing ? "Pause" : "Play"} title={playing ? "Pause" : "Play"} aria-busy={playing && loading} onClick={() => player.toggle()}
      className={`grid shrink-0 place-items-center rounded-full bg-deep text-surface transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent ${playing && loading ? "animate-pulse" : ""} ${className}`}
    >
      <Icon name={playing ? "pause" : "play"} />
    </button>
  );
}

function Shuffle() {
  const { shuffle } = usePlayer();
  return <Button label="Shuffle" on={shuffle} onClick={() => player.setShuffle(!shuffle)}><Icon name="shuffle" /></Button>;
}

function RepeatButton() {
  const { repeat } = usePlayer();
  return (
    <Button label={{ off: "Repeat: off", all: "Repeat: all", one: "Repeat: this song" }[repeat]} on={repeat !== "off"} onClick={() => player.cycleRepeat()}>
      <Icon name="repeat" />
      {repeat === "one" && <span className="absolute top-0.5 right-0.5 grid h-3.5 w-3.5 place-items-center rounded-full bg-accent text-[9px] font-bold text-surface">1</span>}
    </Button>
  );
}

function Volume() {
  const { volume } = usePlayer();
  const before = useRef(1);
  function mute() {
    if (volume > 0) before.current = volume;
    player.setVolume(volume > 0 ? 0 : before.current);
  }
  return (
    <div className="hidden items-center lg:flex">
      <Button label={volume > 0 ? "Mute" : "Unmute"} onClick={mute}><Icon name={volume > 0 ? "volume" : "muted"} /></Button>
      <input type="range" aria-label="Volume" min={0} max={1} step={0.05} value={volume} onChange={(e) => player.setVolume(Number(e.target.value))} className="w-20 accent-[var(--hb-deep)]" />
    </div>
  );
}

function Queue() {
  const { queue, index, playing } = usePlayer();
  const now = useRef<HTMLLIElement>(null);
  useEffect(() => now.current?.scrollIntoView({ block: "nearest" }), []);
  return (
    <section aria-label="Queue" className="flex min-h-0 flex-1 flex-col">
      <div className="flex items-center justify-between gap-3 px-4 py-2">
        <h2 className="text-sm font-semibold">Queue <span className="font-normal text-muted">{index + 1} of {queue.length}</span></h2>
        <button className="text-sm text-deep hover:underline" onClick={() => player.clear()}>Clear</button>
      </div>
      <ol className="relative min-h-0 flex-1 overflow-y-auto border-t border-line">
        {queue.map((q, i) => (
          <li key={q.key} ref={i === index ? now : undefined} className={`flex items-center ${i === index ? "bg-deep-soft" : ""}`}>
            <button aria-current={i === index} onClick={() => (i === index ? player.toggle() : player.go(i))} className="flex min-w-0 flex-1 items-center gap-3 px-4 py-2 text-left hover:bg-bg focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent">
              <span className="w-5 shrink-0 text-right text-xs text-muted tabular-nums">{i === index ? <Icon name={playing ? "pause" : "play"} className="ml-auto h-4 w-4 text-deep" /> : i + 1}</span>
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm">{q.title}</span>
                <span className="block truncate text-xs text-muted">{q.artist} · {q.album.title}</span>
              </span>
              <span className="text-xs text-muted tabular-nums">{clock(q.durationSec)}</span>
            </button>
            <Button label={`Remove ${q.title} from the queue`} onClick={() => player.remove(q.key)} className="mr-2 text-muted"><Icon name="close" className="h-4 w-4" /></Button>
          </li>
        ))}
      </ol>
    </section>
  );
}

export default function PlayerBar() {
  const { queue, index, message } = usePlayer();
  const [open, setOpen] = useState(false);
  const song = queue[index];
  useEffect(() => {
    if (!song) setOpen(false);
  }, [song]);
  useEffect(() => {
    if (!open) return;
    const key = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [open]);
  if (!song) return null;

  return (
    <section aria-label="Player" className="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-surface pb-[env(safe-area-inset-bottom)] shadow-[0_-4px_16px_rgb(0_0_0/0.08)] md:left-60">
      {message && <p role="status" className="bg-bad-soft px-4 py-1.5 text-sm text-bad">{message}</p>}
      {open && (
        <div className="flex max-h-[70vh] flex-col border-b border-line bg-surface md:absolute md:right-4 md:bottom-full md:mb-3 md:w-96 md:overflow-hidden md:rounded-xl md:border md:shadow-lg">
          <div className="flex flex-col gap-1 px-4 pt-4 md:hidden">
            <Seek />
            <div className="flex items-center justify-center gap-3">
              <Shuffle />
              <Button label="Previous" onClick={() => player.previous()}><Icon name="previous" /></Button>
              <PlayPause />
              <Button label="Next" onClick={() => player.next()}><Icon name="next" /></Button>
              <RepeatButton />
            </div>
          </div>
          <Queue />
        </div>
      )}
      <div className="flex items-center gap-2 py-2 pr-1 pl-3 md:gap-3 md:px-4">
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <Link to={`/music/${song.album.id}`} aria-label={`Album: ${song.album.title}`} className="w-12 shrink-0"><Cover album={song.album} className="text-[0px]" /></Link>
          <button type="button" aria-label="Show the queue and controls" onClick={() => setOpen((o) => !o)} className="min-w-0 flex-1 text-left md:hidden">
            <span className="block truncate text-sm font-medium">{song.title}</span>
            <span className="block truncate text-xs text-muted">{song.artist}</span>
          </button>
          <div className="hidden min-w-0 md:block">
            <p className="truncate text-sm font-medium">{song.title}</p>
            <p className="truncate text-xs text-muted">{song.artist}</p>
          </div>
        </div>
        <div className="hidden flex-[1.6] flex-col items-center md:flex">
          <div className="flex items-center gap-1">
            <Shuffle />
            <Button label="Previous" onClick={() => player.previous()}><Icon name="previous" /></Button>
            <PlayPause className="h-9 w-9" />
            <Button label="Next" onClick={() => player.next()}><Icon name="next" /></Button>
            <RepeatButton />
          </div>
          <Seek />
        </div>
        <div className="flex items-center max-md:[&>button]:w-9 md:flex-1 md:justify-end">
          <span className="contents md:hidden">
            <PlayPause className="h-10 w-10" />
            <Button label="Next" onClick={() => player.next()}><Icon name="next" /></Button>
          </span>
          <Volume />
          <Button label="Queue" on={open} onClick={() => setOpen((o) => !o)}><Icon name="queue" /></Button>
          <Button label="Close player" onClick={() => player.clear()} className="text-muted"><Icon name="close" /></Button>
        </div>
      </div>
    </section>
  );
}
