package store

import (
	"context"
	"database/sql"
	"errors"
)

// Replacement states.
const (
	ReplaceDownloading = "downloading"
	ReplaceWaiting     = "waiting"   // downloaded; someone is watching the old file
	ReplaceImporting   = "importing" // being checked and put in place
	ReplaceFailed      = "failed"    // the old file stays; see Error
)

// Replacement is a download meant to take a library file's place.
type Replacement struct {
	MediaFileID int64
	DownloadID  *int64 // nil once the download was removed
	Lang        string // the audio language it is done for
	InfoHash    string
	FileIdx     int
	Name        string
	State       string
	Error       string
}

const replacementCols = `media_file_id, download_id, lang, info_hash, file_idx, name, state, error`

func scanReplacement(row scanner) (*Replacement, error) {
	var r Replacement
	var dl sql.NullInt64
	if err := row.Scan(&r.MediaFileID, &dl, &r.Lang, &r.InfoHash, &r.FileIdx, &r.Name, &r.State, &r.Error); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if dl.Valid {
		r.DownloadID = &dl.Int64
	}
	return &r, nil
}

// StartReplacement records a new replacement, over a failed one. It returns
// ErrDuplicate when the file has one under way.
func (s *Store) StartReplacement(ctx context.Context, r Replacement) error {
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO replacements (media_file_id, download_id, lang, info_hash, file_idx, name, state) VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(media_file_id) DO UPDATE SET download_id = excluded.download_id, lang = excluded.lang, info_hash = excluded.info_hash,
			file_idx = excluded.file_idx, name = excluded.name, state = excluded.state, error = '' WHERE state = 'failed'`,
		r.MediaFileID, r.DownloadID, r.Lang, r.InfoHash, r.FileIdx, r.Name, ReplaceDownloading)
	return changed(res, err, ErrDuplicate)
}

// changed is err, or none when nothing matched.
func changed(res sql.Result, err, none error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return none
	}
	return err
}

// ListReplacements returns all of them.
func (s *Store) ListReplacements(ctx context.Context) ([]Replacement, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+replacementCols+` FROM replacements ORDER BY media_file_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Replacement{}
	for rows.Next() {
		r, err := scanReplacement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// Replacement returns a file's replacement.
func (s *Store) Replacement(ctx context.Context, mediaID int64) (*Replacement, error) {
	return scanReplacement(s.DB.QueryRowContext(ctx, `SELECT `+replacementCols+` FROM replacements WHERE media_file_id = ?`, mediaID))
}

// ReplacementByDownload returns what a download is meant to replace.
func (s *Store) ReplacementByDownload(ctx context.Context, downloadID int64) (*Replacement, error) {
	return scanReplacement(s.DB.QueryRowContext(ctx, `SELECT `+replacementCols+` FROM replacements WHERE download_id = ?`, downloadID))
}

// SetReplacement changes a replacement's state, or returns ErrNotFound when
// it was cancelled.
func (s *Store) SetReplacement(ctx context.Context, mediaID int64, state, msg string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE replacements SET state = ?, error = ? WHERE media_file_id = ?`, state, msg, mediaID)
	return changed(res, err, ErrNotFound)
}

// CancelReplacement forgets a replacement, unless it is being put in place
// (then, and when there is none, it returns ErrNotFound).
func (s *Store) CancelReplacement(ctx context.Context, mediaID int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM replacements WHERE media_file_id = ? AND state <> ?`, mediaID, ReplaceImporting)
	return changed(res, err, ErrNotFound)
}

// ReplaceMediaFile makes the row m.ID describe another file, and forgets its replacement.
func (s *Store) ReplaceMediaFile(ctx context.Context, m *MediaFile) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE media_files SET download_id = (SELECT id FROM downloads WHERE id = ?), path = ?, size = ?, method = ?, resolution = ?, video_codec = ?,
			duration_sec = ?, audio_langs = ?, embedded_subs = ?, os_hash = ?, imported_at = ?, audio_codecs = ?, sub_tracks = ? WHERE id = ?`,
		m.DownloadID, m.Path, m.Size, m.Method, m.Resolution, m.VideoCodec, m.DurationSec, jsonList(m.AudioLangs), jsonList(m.EmbeddedSubs),
		m.OSHash, now(), codecList(m.AudioCodecs), trackList(m.SubTracks), m.ID)
	if err := changed(res, err, ErrNotFound); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM replacements WHERE media_file_id = ?`, m.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveSubtitleFile records a saved subtitle's new path.
func (s *Store) MoveSubtitleFile(ctx context.Context, id int64, path string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE subtitle_files SET path = ? WHERE id = ?`, path, id)
	return err
}
