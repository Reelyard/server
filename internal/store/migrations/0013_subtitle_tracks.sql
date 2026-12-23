-- The subtitle tracks inside each video, as JSON; '' until it was checked.
ALTER TABLE media_files ADD COLUMN sub_tracks TEXT NOT NULL DEFAULT '';
-- How far a saved subtitle was moved, and its text from before that, so
-- moving it again or back never loses lines.
ALTER TABLE subtitle_files ADD COLUMN shift_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE subtitle_files ADD COLUMN original TEXT NOT NULL DEFAULT '';
