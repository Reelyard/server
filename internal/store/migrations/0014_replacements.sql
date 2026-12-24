-- Library files being replaced by another release, because they lack audio in
-- a wanted language. The row goes away once the new file is in place.
CREATE TABLE replacements (
    media_file_id INTEGER PRIMARY KEY REFERENCES media_files(id) ON DELETE CASCADE,
    download_id   INTEGER UNIQUE REFERENCES downloads(id) ON DELETE SET NULL,
    lang          TEXT NOT NULL,             -- the audio it's done for
    info_hash     TEXT NOT NULL,             -- the release, to block it if it's no good
    file_idx      INTEGER NOT NULL DEFAULT -1,
    name          TEXT NOT NULL,
    state         TEXT NOT NULL,             -- downloading | waiting | importing | failed
    error         TEXT NOT NULL DEFAULT ''
);
