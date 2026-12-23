-- 0012: a device can belong to a viewer. It then only sees what the viewer may
-- see, keeps the viewer's progress, and can't manage Reelyard. user_id stays
-- the account that approved it. Deleting the viewer signs the device out,
-- rather than leaving it with the account's rights.

ALTER TABLE devices ADD COLUMN viewer_id INTEGER REFERENCES viewers(user_id) ON DELETE CASCADE;
CREATE INDEX devices_viewer ON devices(viewer_id);
