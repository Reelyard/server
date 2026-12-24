package engine

import (
	"bytes"
	"errors"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// ErrBadTorrent is a magnet link or .torrent file that can't be used.
var ErrBadTorrent = errors.New("that isn't a magnet link or .torrent file Reelyard can use")

// ParseMagnet reads a magnet link into a request for the whole torrent.
func ParseMagnet(link string) (AddRequest, error) {
	m, err := metainfo.ParseMagnetUri(strings.TrimSpace(link))
	if err != nil || m.InfoHash == (metainfo.Hash{}) {
		return AddRequest{}, ErrBadTorrent
	}
	return AddRequest{InfoHash: m.InfoHash.HexString(), Name: m.DisplayName, Sources: m.Trackers}, nil
}

// ParseTorrent reads a .torrent file into a request for the whole torrent,
// and lists the files in it.
func ParseTorrent(b []byte) (AddRequest, []string, error) {
	mi, err := metainfo.Load(bytes.NewReader(b))
	if err != nil {
		return AddRequest{}, nil, ErrBadTorrent
	}
	info, err := mi.UnmarshalInfo()
	if err != nil || !info.HasV1() || info.PieceLength <= 0 {
		return AddRequest{}, nil, ErrBadTorrent
	}
	r := AddRequest{InfoHash: mi.HashInfoBytes().HexString(), Name: info.BestName(), info: mi.InfoBytes}
	for _, tier := range mi.UpvertedAnnounceList() {
		r.Sources = append(r.Sources, tier...)
	}
	var files []string
	for _, f := range info.UpvertedFiles() {
		files = append(files, f.DisplayPath(&info))
	}
	return r, files, nil
}

// isPrivate reports whether a torrent may only use its own trackers.
func isPrivate(mi *metainfo.MetaInfo) bool {
	info, err := mi.UnmarshalInfo()
	return err == nil && info.Private != nil && *info.Private
}
