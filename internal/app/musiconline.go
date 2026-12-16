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
	"strconv"
	"strings"
	"sync"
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

// onlineSave is one Deemix choice for a ☁ song: the song, its album, or a
// chosen Deezer album it is on (albumID).
type onlineSave struct {
	song       mpd.Song
	album      bool
	albumID    int64
	albumTitle string
}

// onlineSaveFound: Lidarr's releases for a ☁ song (S), in the background.
type onlineSaveFound struct {
	song   mpd.Song
	hits   []lidarr.AlbumHit
	err    error
	albums *onlineAlbumsFound // Deezer albums, when not known yet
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
	ms := m.music
	needAlbums := ms.deemixOn() && ms.onlineAlbumsMap()[onlineAlbumsKey(s)] == nil
	if !ms.lidarr.enabled() && !needAlbums {
		m.showOnlineSave(onlineSaveFound{song: s})
		return m, nil, true
	}
	var lc *lidarr.Client
	if ms.lidarr.enabled() {
		lc = ms.lidarr.client
	}
	var dz *deemix.Client
	if needAlbums {
		dz = ms.deemix.client
	}
	info := onlineInfo(s)
	m.notice = fmt.Sprintf("Looking up releases of %q…", info.Title)
	m.renderStatus()
	return m, work(m.s.ctx, "Looking up releases…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		found := onlineSaveFound{song: s}
		var wg sync.WaitGroup
		if dz != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f := lookupOnlineAlbums(ctx, dz, s)
				found.albums = &f
			}()
		}
		if lc != nil {
			found.hits, found.err = lidarrHits(ctx, lc, info)
		}
		wg.Wait()
		return found
	}), true
}

func (m *libraryShell) showOnlineSave(f onlineSaveFound) {
	ms, info := m.music, onlineInfo(f.song)
	var options []spotifyOption
	if ms.deemixOn() {
		options = append(options, spotifyOption{label: "⬇ Just this song (Deemix)", save: &onlineSave{song: f.song}})
	}
	albums := ms.cachedOnlineAlbums(f.song)
	if ms.deemixOn() {
		for _, a := range albums {
			options = append(options, spotifyOption{label: "⬇ Album «" + a.Title + "» (" + albumFacts(a) + ") · Deemix",
				save: &onlineSave{song: f.song, album: true, albumID: a.ID, albumTitle: a.Title}})
		}
	}
	for i := range f.hits {
		h := f.hits[i]
		options = append(options, spotifyOption{label: hitLabel(h), hit: &h})
	}
	if ms.deemixOn() && info.Album != "" && len(f.hits) == 0 && len(albums) == 0 {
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
	if o.albumTitle != "" {
		title = o.albumTitle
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
		if o.albumID > 0 {
			a := deemix.Album{ID: o.albumID, Title: o.albumTitle}
			return musicSaved{title: title, album: true, track: deemix.Track{Album: a.Title, Artist: artist, AlbumID: a.ID},
				err: dz.client.QueueLink(ctx, arl, a.Link())}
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
		if a := msg.albums; a != nil {
			m.music.onlineAlbumsMap()[a.key] = &onlineAlbumsEntry{done: true, albums: a.albums, err: a.err, match: a.match, tracks: a.tracks}
			m.renderMusicDetails()
		}
		m.showOnlineSave(msg)
		return m, nil, true
	case onlineAlbumsDue:
		cmd := m.onlineAlbumsFetch(msg)
		if cmd != nil && m.music.active {
			m.renderMusicDetails() // "… looking up"
		}
		return m, cmd, true
	case onlineAlbumsFound:
		e := m.music.onlineAlbumsMap()[msg.key]
		if e == nil {
			e = &onlineAlbumsEntry{}
			m.music.onlineAlbums[msg.key] = e
		}
		e.loading, e.done, e.albums, e.err = false, true, msg.albums, msg.err
		e.match, e.tracks = msg.match, msg.tracks
		if m.music.active {
			m.renderMusicDetails()
		}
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

// --- albums a ☁ song is on (Details, column 4) ------------------------------

const (
	onlineAlbumsWait  = 500 * time.Millisecond // cursor rests this long first
	onlineAlbumsLimit = 8
)

type onlineAlbumsEntry struct {
	albums  []deemix.Album
	match   int64               // the Deezer album the stream is from (0: none)
	tracks  []deemix.AlbumTrack // its songs
	err     error
	loading bool
	done    bool
}

type onlineAlbumsDue struct {
	key  string
	song mpd.Song
}

type onlineAlbumsFound struct {
	key    string
	albums []deemix.Album
	match  int64
	tracks []deemix.AlbumTrack
	err    error
}

func onlineAlbumsKey(s mpd.Song) string {
	low := func(v string) string { return strings.ToLower(strings.TrimSpace(v)) }
	return low(songArtist(s)) + "\x00" + low(songTitle(s)) + "\x00" + low(s.Album)
}

// lookupOnlineAlbums asks Deezer which albums s is on and, for the album the
// stream says it is from, its songs. A failed track list keeps the albums.
func lookupOnlineAlbums(ctx context.Context, dz *deemix.Client, s mpd.Song) onlineAlbumsFound {
	f := onlineAlbumsFound{key: onlineAlbumsKey(s)}
	albums, err := dz.AlbumsFor(ctx, songArtist(s), songTitle(s), 0)
	if err != nil {
		f.err = err
		return f
	}
	i := deemix.MatchAlbum(albums, s.Album)
	if i >= 0 {
		f.match = albums[i].ID
		if tracks, err := dz.AlbumTracks(ctx, f.match); err == nil {
			f.tracks = tracks
		}
	}
	if len(albums) > onlineAlbumsLimit {
		keep := albums[:onlineAlbumsLimit:onlineAlbumsLimit]
		if i >= onlineAlbumsLimit {
			keep = append(keep[:onlineAlbumsLimit-1:onlineAlbumsLimit-1], albums[i])
		}
		albums = keep
	}
	f.albums = albums
	return f
}

func (ms *musicState) onlineAlbumsMap() map[string]*onlineAlbumsEntry {
	if ms.onlineAlbums == nil {
		ms.onlineAlbums = map[string]*onlineAlbumsEntry{}
	}
	return ms.onlineAlbums
}

// cachedOnlineAlbums: the albums found earlier for s (nil while unknown).
func (ms *musicState) cachedOnlineAlbums(s mpd.Song) []deemix.Album {
	if e := ms.onlineAlbumsMap()[onlineAlbumsKey(s)]; e != nil {
		return e.albums
	}
	return nil
}

// onlineAlbumsSync asks for the albums of the ☁ song in Details once the
// cursor has rested on it; Deezer is asked once per song.
func (m libraryShell) onlineAlbumsSync() tea.Cmd {
	ms := m.music
	if ms == nil || !ms.deemixOn() {
		return nil
	}
	s, ok := m.musicDetailSong()
	if !ok || !mpd.IsRemote(s.File) || songTitle(s) == "" {
		return nil
	}
	key := onlineAlbumsKey(s)
	if e := ms.onlineAlbumsMap()[key]; e != nil {
		return nil
	}
	due := onlineAlbumsDue{key: key, song: s}
	return tea.Tick(onlineAlbumsWait, func(time.Time) tea.Msg { return due })
}

func (m libraryShell) onlineAlbumsFetch(due onlineAlbumsDue) tea.Cmd {
	ms := m.music
	s, ok := m.musicDetailSong()
	if !ok || onlineAlbumsKey(s) != due.key || !ms.deemixOn() {
		return nil // the cursor moved on
	}
	if ms.onlineAlbumsMap()[due.key] != nil {
		return nil
	}
	ms.onlineAlbums[due.key] = &onlineAlbumsEntry{loading: true}
	client := ms.deemix.client
	return work(m.s.ctx, "Looking up albums…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
		defer cancel()
		return lookupOnlineAlbums(ctx, client, due.song)
	})
}

func albumFacts(a deemix.Album) string {
	parts := nonEmpty(a.Year, a.Kind())
	if a.Tracks > 0 {
		parts = append(parts, fmt.Sprintf("%d tracks", a.Tracks))
	}
	return strings.Join(parts, ", ")
}

// onlineAlbumsText is the "Also on" block in Details; empty while unknown or
// when nothing was found (the plain view stays then).
func (ms *musicState) onlineAlbumsText(s mpd.Song) string {
	e := ms.onlineAlbumsMap()[onlineAlbumsKey(s)]
	switch {
	case e == nil || e.err != nil || (e.done && len(e.albums) == 0):
		return ""
	case e.loading:
		return "\n… looking up the albums it is on\n"
	}
	var b strings.Builder
	b.WriteString(ms.onlineTracklist(s, e))
	b.WriteString("\nOn these albums\n")
	for _, a := range e.albums {
		mark := "·"
		if ms.ownsAlbum(a.Title) {
			mark = "✓"
		}
		fmt.Fprintf(&b, "%s %s (%s)\n", mark, a.Title, albumFacts(a))
	}
	return b.String()
}

// ownsAlbum: an album with this name is in the MPD library.
func (ms *musicState) ownsAlbum(title string) bool {
	for _, a := range ms.albums {
		if strings.EqualFold(strings.TrimSpace(a.Album), strings.TrimSpace(title)) {
			return true
		}
	}
	return false
}

// onlineTracklist: the songs on the album the ☁ stream is from, ▶ at the
// song itself; empty when Deezer has no such album or no track list.
func (ms *musicState) onlineTracklist(s mpd.Song, e *onlineAlbumsEntry) string {
	if e.match == 0 || len(e.tracks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, a := range e.albums {
		if a.ID == e.match {
			fmt.Fprintf(&b, "\n%s (%s)\n", a.Title, albumFacts(a))
		}
	}
	discs := e.tracks[len(e.tracks)-1].Disc > 1
	width := len(strconv.Itoa(len(e.tracks)))
	marked := false
	for _, t := range e.tracks {
		mark := " "
		if !marked && deemix.SameTitle(t.Title, songTitle(s)) && (s.Track <= 0 || s.Track == t.Position || !hasTrack(e.tracks, s.Track, songTitle(s))) {
			mark, marked = "▶", true
		}
		num := fmt.Sprintf("%*d", width, t.Position)
		if discs {
			num = fmt.Sprintf("%d-%0*d", t.Disc, width, t.Position)
		}
		title := t.Title
		if t.Artist != "" && !strings.EqualFold(t.Artist, songArtist(s)) {
			title += " — " + t.Artist
		}
		fmt.Fprintf(&b, "%s %s %s  %s\n", mark, num, title, clock(t.Duration))
	}
	return b.String()
}

// hasTrack: the song with this title sits at position pos.
func hasTrack(tracks []deemix.AlbumTrack, pos int, title string) bool {
	for _, t := range tracks {
		if t.Position == pos && deemix.SameTitle(t.Title, title) {
			return true
		}
	}
	return false
}
