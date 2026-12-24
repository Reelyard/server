// Uploading music from this computer: collecting the files someone picked or
// dropped, and sending them with progress.

export type Picked = { file: File; path: string };

const WANTED = /\.(flac|mp3|m4a|aac|ogg|oga|opus|wav|aiff?|wma|ape|wv|dsf|mka|zip|jpe?g|png|webp|gif|pdf|txt|lrc|cue|log|nfo|m3u8?)$/i;
const MUSIC = /\.(flac|mp3|m4a|aac|ogg|oga|opus|wav|aiff?|wma|ape|wv|dsf|mka|zip)$/i;

// usable leaves out files the server wouldn't take. It is empty when there is
// no music among them.
export function usable(list: Picked[]) {
  const ok = list.filter((p) => WANTED.test(p.path) && !p.path.split("/").some((s) => s.startsWith(".")));
  return ok.some((p) => MUSIC.test(p.path)) ? ok : [];
}

export function fromInput(files: FileList): Picked[] {
  return Array.from(files, (file) => ({ file, path: file.webkitRelativePath || file.name }));
}

// fromDrop reads dropped files and folders. The entries must be taken before
// the first await: browsers empty the DataTransfer afterwards.
export async function fromDrop(data: DataTransfer): Promise<Picked[]> {
  const entries = Array.from(data.items, (i) => i.webkitGetAsEntry()).filter((e) => e !== null);
  const out: Picked[] = [];
  async function add(e: FileSystemEntry, dir: string) {
    const path = dir + e.name;
    if (e.isFile) {
      out.push({ file: await new Promise<File>((ok, no) => (e as FileSystemFileEntry).file(ok, no)), path });
      return;
    }
    const reader = (e as FileSystemDirectoryEntry).createReader();
    for (;;) {
      // Browsers hand out a folder in parts, an empty one last.
      const part = await new Promise<FileSystemEntry[]>((ok, no) => reader.readEntries(ok, no));
      if (part.length === 0) return;
      for (const child of part) await add(child, path + "/");
    }
  }
  for (const e of entries) await add(e, "");
  return out;
}

function send(url: string, file: File, onProgress: (sent: number) => void, signal: AbortSignal) {
  return new Promise<void>((ok, no) => {
    const x = new XMLHttpRequest(); // fetch can't report upload progress
    const stop = () => x.abort();
    signal.addEventListener("abort", stop);
    x.open("PUT", url);
    x.upload.onprogress = (e) => onProgress(e.loaded);
    x.onload = () => {
      if (x.status < 300) return ok();
      let message = `The server answered ${x.status}.`;
      try {
        message = JSON.parse(x.responseText).error || message;
      } catch {
        /* not JSON */
      }
      no(new Error(message));
    };
    x.onerror = () => no(new Error("The connection to Reelyard was lost."));
    x.onabort = () => no(new DOMException("Cancelled", "AbortError"));
    x.onloadend = () => signal.removeEventListener("abort", stop);
    x.send(file);
  });
}

// uploadMusic sends files one by one and then has the server import them.
export async function uploadMusic(files: Picked[], onProgress: (fraction: number) => void, signal: AbortSignal) {
  const batch = Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, "0")).join("");
  const url = `/api/v1/music/uploads/${batch}`;
  const total = files.reduce((n, f) => n + f.file.size, 0) || 1;
  let done = 0;
  for (const f of files) {
    signal.throwIfAborted();
    await send(`${url}?path=${encodeURIComponent(f.path)}`, f.file, (sent) => onProgress((done + sent) / total), signal);
    done += f.file.size;
    onProgress(done / total);
  }
  const res = await fetch(url, { method: "POST", credentials: "same-origin" });
  if (!res.ok) throw new Error("The files arrived, but Reelyard couldn't start importing them.");
}
