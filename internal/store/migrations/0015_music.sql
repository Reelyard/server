-- 0015: the music library, an index of the Music folder. The files' own tags
-- are the truth: these rows can be rebuilt by scanning the folder again.

CREATE TABLE music_albums (
    id               INTEGER PRIMARY KEY,
    dir              TEXT    NOT NULL,             -- relative to the library folder
    artist           TEXT    NOT NULL,             -- the album's artist
    title            TEXT    NOT NULL,
    artist_key       TEXT    NOT NULL,             -- lower case, to match and sort by
    title_key        TEXT    NOT NULL,
    year             INTEGER NOT NULL DEFAULT 0,
    cover            TEXT    NOT NULL DEFAULT '',  -- relative to the library folder
    mb_release_group TEXT    NOT NULL DEFAULT '',  -- MusicBrainz id
    looked_up_at     TEXT    NOT NULL DEFAULT '',  -- last MusicBrainz answer
    added_at         TEXT    NOT NULL,
    UNIQUE (dir, artist_key, title_key)
);
CREATE INDEX music_albums_artist ON music_albums(artist_key, year);

CREATE TABLE music_tracks (
    id           INTEGER PRIMARY KEY,
    album_id     INTEGER NOT NULL REFERENCES music_albums(id) ON DELETE CASCADE,
    path         TEXT    NOT NULL UNIQUE,          -- relative to the library folder
    title        TEXT    NOT NULL,
    artist       TEXT    NOT NULL,
    disc         INTEGER NOT NULL DEFAULT 0,
    track        INTEGER NOT NULL DEFAULT 0,
    duration_sec INTEGER NOT NULL DEFAULT 0,
    codec        TEXT    NOT NULL DEFAULT '',      -- ffprobe name: flac, mp3, aac, …
    bitrate      INTEGER NOT NULL DEFAULT 0,       -- bits per second
    sample_rate  INTEGER NOT NULL DEFAULT 0,
    bit_depth    INTEGER NOT NULL DEFAULT 0,       -- 0 for lossy files
    size         INTEGER NOT NULL,
    mtime        INTEGER NOT NULL,                 -- Unix nanoseconds, to notice changes
    added_at     TEXT    NOT NULL
);
CREATE INDEX music_tracks_album ON music_tracks(album_id, disc, track);
