package app

// nml: column 1 view "New": the albums that came into the library last,
// newest first, with the day they arrived. Source: Navidrome's "newest"
// list (when it first scanned the album) when Navidrome is set up, else
// MPD's "added" time (MPD 0.24+; older MPD: file time). A database rebuild
// gives every song the same added time: such a day is not shown.

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/ui"
)

const (
	newAlbums     = 50   // albums shown
	newSongs      = 3000 // MPD songs read (newest first)
	newSince      = 365 * 24 * time.Hour
	newBulkAlbums = 40 // more albums on one day = a rescan, not downloads
	newTimeout    = 20 * time.Second
)

type newAlbum struct {
	source string // nd:album:<id> or album:<artist>\x00<album>
	name   string
	artist string
	at     time.Time
	tracks int
}

type musicNew struct {
	list []newAlbum
	err  error
}

type newState struct {
	list   []newAlbum
	loaded bool
	err    string
}

func (m libraryShell) musicLoadNew() tea.Cmd {
	ms := m.music
	nd, mc := ms.nd, ms.client
	return work(m.s.ctx, "Loading new albums…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, newTimeout)
		defer cancel()
		if nd != nil {
			albums, err := nd.client.NewestAlbums(ctx, newAlbums)
			if err != nil {
				return musicNew{err: err}
			}
			list := make([]newAlbum, 0, len(albums))
			for _, a := range albums {
				list = append(list, newAlbum{source: ndAlbumPfx + a.ID, name: a.Name, artist: a.Artist, at: a.Created, tracks: a.SongCount})
			}
			return musicNew{list: list}
		}
		songs, err := mc.RecentlyAdded(ctx, time.Now().Add(-newSince), newSongs)
		if err != nil {
			return musicNew{err: err}
		}
		return musicNew{list: groupNew(songs, newAlbums)}
	})
}

// groupNew turns songs (newest first) into albums, newest first. It stops
// at a day with more than newBulkAlbums albums: a database rebuild.
func groupNew(songs []mpd.Song, max int) []newAlbum {
	type key struct{ artist, album string }
	index := map[key]int{}
	perDay := map[string]map[key]bool{}
	var out []newAlbum
	for _, s := range songs {
		at, err := time.Parse(time.RFC3339, s.Added)
		if err != nil || s.Album == "" {
			continue
		}
		artist := s.AlbumArtist
		if artist == "" {
			artist = s.Artist
		}
		k := key{artist, s.Album}
		day := at.Local().Format(time.DateOnly)
		if perDay[day] == nil {
			perDay[day] = map[key]bool{}
		}
		perDay[day][k] = true
		if len(perDay[day]) > newBulkAlbums {
			// a rescan: drop this day's albums and everything older
			kept := out[:0]
			for _, a := range out {
				if a.at.Local().Format(time.DateOnly) != day {
					kept = append(kept, a)
				}
			}
			return kept
		}
		if i, ok := index[k]; ok {
			out[i].tracks++
			continue
		}
		if len(out) == max {
			continue
		}
		index[k] = len(out)
		out = append(out, newAlbum{source: albumSource(mpd.AlbumRef{Artist: artist, Album: s.Album}), name: s.Album, artist: artist, at: at, tracks: 1})
	}
	return out
}

// newWhen is a short, fixed-width arrival label: a time today, a weekday
// this week, else the date.
func newWhen(at, now time.Time) string {
	if at.IsZero() {
		return "     "
	}
	at, now = at.Local(), now.Local()
	y1, m1, d1 := at.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return at.Format("15:04")
	case now.Sub(at) < 6*24*time.Hour:
		return at.Format("Mon") + "  "
	default:
		return at.Format("02 Jan")
	}
}

func (ms *musicState) newItems() []ui.Item {
	st := ms.newest
	switch {
	case st == nil || (!st.loaded && st.err == ""):
		return []ui.Item{{ID: ndErrorID, Title: "… loading new albums", Channel: "New"}}
	case st.err != "":
		return []ui.Item{{ID: ndErrorID, Title: "⚠ New albums: " + st.err, Channel: "New"}}
	}
	now := time.Now()
	items := make([]ui.Item, 0, len(st.list))
	for _, a := range st.list {
		title := newWhen(a.at, now) + "  " + a.name
		if a.artist != "" {
			title += " — " + a.artist
		}
		if strings.HasPrefix(a.source, ndAlbumPfx) && ms.nd.isStarredAlbumID(strings.TrimPrefix(a.source, ndAlbumPfx)) {
			title = "★ " + title
		}
		items = append(items, ui.Item{ID: a.source, Title: title, Channel: a.artist})
	}
	return items
}

// newName: the album name for a New-view source (sourceLabel).
func (ms *musicState) newName(source string) (string, bool) {
	if ms.newest == nil {
		return "", false
	}
	for _, a := range ms.newest.list {
		if a.source == source {
			return a.name, true
		}
	}
	return "", false
}

func (m libraryShell) updateNew(msg tea.Msg) (libraryShell, tea.Cmd, bool) {
	got, ok := msg.(musicNew)
	if !ok || m.music == nil {
		return m, nil, false
	}
	ms := m.music
	if ms.newest == nil {
		ms.newest = &newState{}
	}
	if got.err != nil {
		ms.newest.err = got.err.Error()
	} else {
		ms.newest.list, ms.newest.loaded, ms.newest.err = got.list, true, ""
	}
	if ms.active && ms.libView == viewNew {
		m.renderMusic()
		return m, m.musicSyncSelection(), true
	}
	return m, nil, true
}
