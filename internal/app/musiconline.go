package app

// nml: online music through an Octo server (navidrome_url pointing at Octo).
// The "Online" search tab lists library songs and songs you do not have yet
// (☁); those play as streams in MPD with their tags (addtagid). S saves the
// chosen ☁ song to the library: Deezer finds it, Deemix downloads it into
// the music folder (ARL from Lidarr's Deemix plugin), then MPD rescans.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/nomedialoaded/nomediaplayer/internal/deemix"
	"github.com/nomedialoaded/nomediaplayer/internal/lidarr"
	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/spotifylink"
	"github.com/nomedialoaded/nomediaplayer/internal/subsonic"
)

const (
	// onlineSearchCount stays above Octo's SEARCH_LIBRARY_ONLY_UP_TO (12 by
	// default): smaller searches only look in the library.
	onlineSearchCount = 50
	onlineTimeout     = 30 * time.Second
	// savedRescanAfter: Deemix usually has the file within seconds; MPD then
	// needs an update to list it.
	savedRescanAfter = 20 * time.Second
)

type deemixState struct {
	client *deemix.Client
	arl    string // from config; empty = ask Lidarr each time
	err    string
}

func newDeemixState(url, arl string) *deemixState {
	c, err := deemix.New(url)
	if c == nil && err == nil {
		return nil
	}
	st := &deemixState{client: c, arl: strings.TrimSpace(arl)}
	if err != nil {
		st.err = err.Error()
	}
	return st
}

func isOnlineSource(source string) bool {
	return strings.HasPrefix(source, searchPrefix+searchScopes[onlineScope].id+":")
}

// onlineSong turns a Subsonic song into an MPD song: library songs are
// matched to their MPD file, ☁ songs get a stream URL.
func onlineSong(ctx context.Context, nd *ndState, mc *mpd.Client, s subsonic.Song) mpd.Song {
	if !s.Online() {
		return nd.resolve(ctx, mc, s)
	}
	out := mpd.Song{Title: s.Title, Artist: s.Artist, Album: s.Album, Track: s.Track, Disc: s.Disc, Duration: s.Duration, Pos: -1, ID: -1}
	if s.Year > 0 {
		out.Date = fmt.Sprint(s.Year)
	}
	if u, err := nd.client.StreamURL(s.ID); err == nil {
		out.File = u
	}
	return out
}

func (m libraryShell) musicLoadOnline(source string) tea.Cmd {
	nd, mc := m.music.nd, m.music.client
	query := strings.TrimPrefix(source, searchPrefix+searchScopes[onlineScope].id+":")
	if nd == nil {
		return func() tea.Msg {
			return musicTracks{source: source, err: errors.New("Navidrome/Octo not set up (navidrome_url)")}
		}
	}
	return work(m.s.ctx, "Searching online…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		list, err := nd.client.SearchSongs(ctx, query, onlineSearchCount)
		if err != nil {
			return musicTracks{source: source, err: err}
		}
		tracks := make([]mpd.Song, len(list))
		for i, s := range list {
			tracks[i] = onlineSong(ctx, nd, mc, s)
		}
		return musicTracks{source: source, tracks: tracks, nd: list}
	})
}

// --- keys -------------------------------------------------------------------

type musicSaved struct {
	title string
	album bool
	track deemix.Track
	err   error
}

// onlineSave is one Deemix choice for a ☁ song: the song or its album.
type onlineSave struct {
	song  mpd.Song
	album bool
}

// onlineSaveFound: Lidarr's releases for a ☁ song (S), in the background.
type onlineSaveFound struct {
	song mpd.Song
	hits []lidarr.AlbumHit
	err  error
}

type musicSavedRescan struct{}

// onlineTarget: the chosen track (or queue entry, else what plays).
func (m libraryShell) onlineTarget() (mpd.Song, bool) {
	s, _, ok := m.ndTarget()
	return s, ok
}

func (m libraryShell) onlineKey(key string) (libraryShell, tea.Cmd, bool) {
	ms := m.music
	switch key {
	case "S":
		s, ok := m.onlineTarget()
		if !ok {
			return m, nil, true
		}
		switch {
		case s.File == "":
			m.notice = "Pick a ☁ online track first"
		case !mpd.IsRemote(s.File):
			m.notice = fmt.Sprintf("%q is already in your library", songTitle(s))
		case !ms.deemixOn() && ms.deemix != nil && ms.deemix.err != "" && !ms.lidarr.enabled():
			m.notice = "Deemix: " + ms.deemix.err
		case !ms.deemixOn() && !ms.lidarr.enabled():
			m.notice = "Nothing to save with: set deemix_url (song or album) or Lidarr (album)"
		default:
			return m.openOnlineSave(s)
		}
		m.renderStatus()
		return m, nil, true
	case "p", "b", "B":
		// Online songs are not in Navidrome: a favourite or playlist entry
		// needs the file first.
		if s, ok := m.onlineTarget(); ok && mpd.IsRemote(s.File) {
			m.notice = "☁ Online track: S saves it to your library first"
			m.renderStatus()
			return m, nil, true
		}
	}
	return m, nil, false
}

func (ms *musicState) deemixOn() bool {
	return ms.deemix != nil && ms.deemix.client != nil && ms.deemix.err == ""
}

func onlineInfo(s mpd.Song) spotifylink.Info {
	year := s.Date
	if len(year) > 4 {
		year = year[:4]
	}
	artist := songArtist(s)
	return spotifylink.Info{Kind: spotifylink.Track, Title: songTitle(s), Artist: artist, Artists: []string{artist}, Album: s.Album, Year: year}
}

// openOnlineSave (S on a ☁ song) offers: just this song (Deemix), the
// releases Lidarr knows (album, single), or without Lidarr the whole album
// through Deemix. Lidarr is asked in the background first.
func (m libraryShell) openOnlineSave(s mpd.Song) (libraryShell, tea.Cmd, bool) {
	if !m.music.lidarr.enabled() {
		m.showOnlineSave(onlineSaveFound{song: s})
		return m, nil, true
	}
	lc := m.music.lidarr.client
	info := onlineInfo(s)
	m.notice = fmt.Sprintf("Looking up %q in Lidarr…", info.Title)
	m.renderStatus()
	return m, work(m.s.ctx, "Looking up releases…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		hits, err := lidarrHits(ctx, lc, info)
		return onlineSaveFound{song: s, hits: hits, err: err}
	}), true
}

func (m *libraryShell) showOnlineSave(f onlineSaveFound) {
	ms, info := m.music, onlineInfo(f.song)
	var options []spotifyOption
	if ms.deemixOn() {
		options = append(options, spotifyOption{label: "⬇ Just this song (Deemix)", save: &onlineSave{song: f.song}})
	}
	for i := range f.hits {
		h := f.hits[i]
		options = append(options, spotifyOption{label: hitLabel(h), hit: &h})
	}
	if ms.deemixOn() && info.Album != "" && len(f.hits) == 0 {
		options = append(options, spotifyOption{label: fmt.Sprintf("⬇ Whole album «%s» (Deemix)", info.Album), save: &onlineSave{song: f.song, album: true}})
	}
	if len(options) == 0 {
		m.notice = fmt.Sprintf("%q: no release found via Lidarr", info.Title)
		if f.err != nil {
			m.notice = "Lidarr: " + f.err.Error()
		}
		m.renderStatus()
		return
	}
	heading := fmt.Sprintf("☁ Save «%s» — %s", info.Title, info.Artist)
	if d := strings.Join(nonEmpty(info.Album, info.Year), ", "); d != "" {
		heading += " (" + d + ")"
	}
	hint := "j/k choose · Enter save · Esc cancel"
	if ms.lidarr.enabled() {
		hint += " · Lidarr fetches whole releases"
		if f.err != nil {
			hint += " · Lidarr: " + f.err.Error()
		}
	}
	ms.spotifyState().pick = &spotifyPick{info: info, options: options, heading: heading, hint: hint}
	m.notice = ""
	m.renderSpotifyPick()
	m.renderStatus()
}

func (m libraryShell) saveOnline(o onlineSave) tea.Cmd {
	s := o.song
	dz := m.music.deemix
	var lc *lidarr.Client
	if m.music.lidarr != nil {
		lc = m.music.lidarr.client
	}
	title, artist := songTitle(s), songArtist(s)
	if o.album && s.Album != "" {
		title = s.Album
	}
	return work(m.s.ctx, "Saving to library…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		arl := dz.arl
		if arl == "" {
			if lc == nil {
				return musicSaved{title: title, album: o.album, err: errors.New("no Deezer ARL: set deemix_arl or Lidarr with the Deemix plugin")}
			}
			var err error
			if arl, err = lc.DeemixARL(ctx); err != nil {
				return musicSaved{title: title, album: o.album, err: err}
			}
		}
		t, err := dz.client.FindTrack(ctx, artist, songTitle(s), s.Duration)
		if err != nil {
			return musicSaved{title: title, album: o.album, err: err}
		}
		if o.album {
			return musicSaved{title: title, album: true, track: t, err: dz.client.QueueAlbum(ctx, arl, t)}
		}
		return musicSaved{title: title, track: t, err: dz.client.Queue(ctx, arl, t)}
	})
}

func (m libraryShell) updateOnline(msg tea.Msg) (libraryShell, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case onlineSaveFound:
		m.showOnlineSave(msg)
		return m, nil, true
	case musicSaved:
		if msg.err != nil {
			m.notice = fmt.Sprintf("Saving %q failed: %v", msg.title, msg.err)
			m.renderStatus()
			return m, nil, true
		}
		m.notice = fmt.Sprintf("⬇ %q — %s is downloading (Deezer: %s) · in the library in about a minute", msg.track.Title, msg.track.Artist, msg.track.Album)
		if msg.album {
			m.notice = fmt.Sprintf("⬇ Album %q — %s is downloading via Deemix · in the library in a few minutes", msg.track.Album, msg.track.Artist)
		}
		m.renderStatus()
		return m, tea.Tick(savedRescanAfter, func(time.Time) tea.Msg { return musicSavedRescan{} }), true
	case musicSavedRescan:
		return m, tea.Batch(
			m.musicDo("Updating library…", false, func(ctx context.Context, c *mpd.Client) error { return c.Update(ctx) }),
			m.musicLoadArtists(),
		), true
	}
	return m, nil, false
}
