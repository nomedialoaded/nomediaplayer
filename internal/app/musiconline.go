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
	track deemix.Track
	err   error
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
		case ms.deemix == nil:
			m.notice = "Deemix not set up (deemix_url in config.toml)"
		case ms.deemix.err != "":
			m.notice = "Deemix: " + ms.deemix.err
		default:
			m.notice = fmt.Sprintf("⬇ Saving %q…", songTitle(s))
			m.renderStatus()
			return m, m.saveOnline(s), true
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

func (m libraryShell) saveOnline(s mpd.Song) tea.Cmd {
	dz := m.music.deemix
	var lc *lidarr.Client
	if m.music.lidarr != nil {
		lc = m.music.lidarr.client
	}
	title, artist := songTitle(s), songArtist(s)
	return work(m.s.ctx, "Saving to library…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		arl := dz.arl
		if arl == "" {
			if lc == nil {
				return musicSaved{title: title, err: errors.New("no Deezer ARL: set deemix_arl or Lidarr with the Deemix plugin")}
			}
			var err error
			if arl, err = lc.DeemixARL(ctx); err != nil {
				return musicSaved{title: title, err: err}
			}
		}
		t, err := dz.client.FindTrack(ctx, artist, title, s.Duration)
		if err != nil {
			return musicSaved{title: title, err: err}
		}
		return musicSaved{title: title, track: t, err: dz.client.Queue(ctx, arl, t)}
	})
}

func (m libraryShell) updateOnline(msg tea.Msg) (libraryShell, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case musicSaved:
		if msg.err != nil {
			m.notice = fmt.Sprintf("Saving %q failed: %v", msg.title, msg.err)
			m.renderStatus()
			return m, nil, true
		}
		m.notice = fmt.Sprintf("⬇ %q — %s is downloading (Deezer: %s) · in the library in about a minute", msg.track.Title, msg.track.Artist, msg.track.Album)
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
