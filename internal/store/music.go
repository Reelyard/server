package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// MusicAlbum is an album in the library's Music folder.
type MusicAlbum struct {
	ID     int64  `json:"id"`
	Dir    string `json:"dir"`
	Artist string `json:"artist"`
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	// Cover is the picture's path in the library ("" when there is none).
	Cover          string    `json:"cover,omitempty"`
	MBReleaseGroup string    `json:"mbReleaseGroup,omitempty"`
	AddedAt        time.Time `json:"addedAt"`
	// Totals over the album's tracks.
	Tracks      int   `json:"tracks"`
	DurationSec int   `json:"durationSec"`
	Size        int64 `json:"size"`
}

// MusicTrack is a music file in the library.
type MusicTrack struct {
	ID          int64     `json:"id"`
	AlbumID     int64     `json:"albumId"`
	Path        string    `json:"path"`
	Title       string    `json:"title"`
	Artist      string    `json:"artist"`
	Disc        int       `json:"disc,omitempty"`
	Track       int       `json:"track,omitempty"`
	DurationSec int       `json:"durationSec"`
	Codec       string    `json:"codec"`
	Bitrate     int       `json:"bitrate,omitempty"`
	SampleRate  int       `json:"sampleRate,omitempty"`
	BitDepth    int       `json:"bitDepth,omitempty"`
	Size        int64     `json:"size"`
	MTime       int64     `json:"-"`
	AddedAt     time.Time `json:"addedAt"`
}

// MusicKey is how artist and album names are compared.
func MusicKey(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

const albumCols = `a.id, a.dir, a.artist, a.title, a.year, a.cover, a.mb_release_group, a.added_at,
	COUNT(t.id), COALESCE(SUM(t.duration_sec), 0), COALESCE(SUM(t.size), 0)
	FROM music_albums a LEFT JOIN music_tracks t ON t.album_id = a.id`

func scanAlbum(row scanner) (*MusicAlbum, error) {
	var a MusicAlbum
	var added string
	err := row.Scan(&a.ID, &a.Dir, &a.Artist, &a.Title, &a.Year, &a.Cover, &a.MBReleaseGroup, &added, &a.Tracks, &a.DurationSec, &a.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.AddedAt = parseTime(added)
	return &a, nil
}

func (s *Store) albums(ctx context.Context, rest string, args ...any) ([]MusicAlbum, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+albumCols+` `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MusicAlbum{}
	for rows.Next() {
		a, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// ListMusicAlbums returns every album, by artist and year.
func (s *Store) ListMusicAlbums(ctx context.Context) ([]MusicAlbum, error) {
	return s.albums(ctx, `GROUP BY a.id ORDER BY a.artist_key, a.year, a.title_key, a.id`)
}

// GetMusicAlbum returns one album.
func (s *Store) GetMusicAlbum(ctx context.Context, id int64) (*MusicAlbum, error) {
	return scanAlbum(s.DB.QueryRowContext(ctx, `SELECT `+albumCols+` WHERE a.id = ? GROUP BY a.id`, id))
}

// MusicAlbumsToLookUp lists albums without a cover or year that MusicBrainz
// hasn't been asked about since before.
func (s *Store) MusicAlbumsToLookUp(ctx context.Context, before time.Time) ([]MusicAlbum, error) {
	return s.albums(ctx, `WHERE (a.cover = '' OR a.year = 0) AND a.looked_up_at < ? GROUP BY a.id ORDER BY a.id`,
		before.UTC().Format(time.RFC3339Nano))
}

const trackCols = `id, album_id, path, title, artist, disc, track, duration_sec, codec, bitrate, sample_rate, bit_depth, size, mtime, added_at`

func (s *Store) tracks(ctx context.Context, rest string, args ...any) ([]MusicTrack, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+trackCols+` FROM music_tracks `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MusicTrack{}
	for rows.Next() {
		var t MusicTrack
		var added string
		if err := rows.Scan(&t.ID, &t.AlbumID, &t.Path, &t.Title, &t.Artist, &t.Disc, &t.Track, &t.DurationSec, &t.Codec,
			&t.Bitrate, &t.SampleRate, &t.BitDepth, &t.Size, &t.MTime, &added); err != nil {
			return nil, err
		}
		t.AddedAt = parseTime(added)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListMusicTracks returns an album's tracks in playing order.
func (s *Store) ListMusicTracks(ctx context.Context, albumID int64) ([]MusicTrack, error) {
	return s.tracks(ctx, `WHERE album_id = ? ORDER BY disc, track, path`, albumID)
}

// GetMusicTrack returns one track.
func (s *Store) GetMusicTrack(ctx context.Context, id int64) (*MusicTrack, error) {
	ts, err := s.tracks(ctx, `WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, ErrNotFound
	}
	return &ts[0], nil
}

// AllMusicTracks returns every track.
func (s *Store) AllMusicTracks(ctx context.Context) ([]MusicTrack, error) {
	return s.tracks(ctx, `ORDER BY path`)
}

// SaveMusicAlbum stores an album found in the Music folder and its tracks.
// An album already known by its folder and names keeps its id, and its year,
// cover and MusicBrainz id when a has none. Tracks keep theirs by path.
func (s *Store) SaveMusicAlbum(ctx context.Context, a *MusicAlbum, tracks []MusicTrack) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO music_albums (dir, artist, title, artist_key, title_key, year, cover, mb_release_group, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(dir, artist_key, title_key) DO UPDATE SET artist = excluded.artist, title = excluded.title,
			year = CASE WHEN excluded.year > 0 THEN excluded.year ELSE year END,
			cover = CASE WHEN excluded.cover != '' THEN excluded.cover ELSE cover END,
			mb_release_group = CASE WHEN excluded.mb_release_group != '' THEN excluded.mb_release_group ELSE mb_release_group END
		RETURNING id`,
		a.Dir, a.Artist, a.Title, MusicKey(a.Artist), MusicKey(a.Title), a.Year, a.Cover, a.MBReleaseGroup, now()).Scan(&id); err != nil {
		return 0, err
	}
	for _, t := range tracks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO music_tracks (album_id, path, title, artist, disc, track, duration_sec, codec, bitrate,
				sample_rate, bit_depth, size, mtime, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET album_id = excluded.album_id, title = excluded.title, artist = excluded.artist,
				disc = excluded.disc, track = excluded.track, duration_sec = excluded.duration_sec, codec = excluded.codec,
				bitrate = excluded.bitrate, sample_rate = excluded.sample_rate, bit_depth = excluded.bit_depth,
				size = excluded.size, mtime = excluded.mtime`,
			id, t.Path, t.Title, t.Artist, t.Disc, t.Track, t.DurationSec, t.Codec, t.Bitrate, t.SampleRate, t.BitDepth,
			t.Size, t.MTime, now()); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// DeleteMusicTracks forgets tracks whose files are gone, and albums left
// without any.
func (s *Store) DeleteMusicTracks(ctx context.Context, ids []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM music_tracks WHERE id = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM music_albums WHERE id NOT IN (SELECT album_id FROM music_tracks)`); err != nil {
		return err
	}
	return tx.Commit()
}

// SetMusicCover records an album's cover ("" when its file is gone).
func (s *Store) SetMusicCover(ctx context.Context, id int64, cover string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE music_albums SET cover = ? WHERE id = ?`, cover, id)
	return err
}

// SetMusicLookup records what MusicBrainz said about an album. An empty id
// means it doesn't know the album; the year only fills in a missing one.
func (s *Store) SetMusicLookup(ctx context.Context, id int64, releaseGroup string, year int) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE music_albums SET looked_up_at = ?,
		mb_release_group = CASE WHEN ? != '' THEN ? ELSE mb_release_group END,
		year = CASE WHEN year = 0 THEN ? ELSE year END WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), releaseGroup, releaseGroup, year, id)
	return err
}
