package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/nomedialoaded/nomediaplayer/internal/lidarr"
	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/subsonic"
	"github.com/nomedialoaded/nomediaplayer/internal/ui"
)

const (
	testStreamBase = "http://octo.lan:5274"
	testStream     = testStreamBase + "/rest/stream?id=o1&t=x"
)

func onlineShell(t *testing.T) libraryShell {
	t.Helper()
	m := ndTestShell()
	m.music.octo = true
	m.renderMusic()
	src := searchSource(onlineScope, "doe maar")
	m.music.source = src
	m.music.lastSearch = &searchResult{query: "doe maar", scope: onlineScope, count: -1}
	updated, _, _ := m.updateMusic(musicTracks{source: src,
		tracks: []mpd.Song{
			{File: "Doe Maar/x.mp3", Title: "De Bom", Artist: "Doe Maar"},
			{File: testStream, Title: "Nix Voor Jou", Artist: "Doe Maar", Duration: 249},
		},
		nd: []subsonic.Song{{ID: "l1", Path: "Doe Maar/x.mp3", Title: "De Bom"}, {ID: "o1", Title: "Nix Voor Jou"}},
	})
	m = updated
	m.Model = m.Model.Select(ui.Podcasts, src).WithFocus(ui.Episodes)
	return m
}

func selectTrack(m libraryShell, i int) libraryShell {
	m.Model = m.Model.Select(ui.Episodes, "track:"+string(rune('0'+i)))
	return m
}

func TestOnlineScopeOnlyWithOcto(t *testing.T) {
	m := ndTestShell()
	if m.music.scopeOn(onlineScope) {
		t.Fatal("plain Navidrome (octo off) has no Online tab")
	}
	m.music.octo = true
	if !m.music.scopeOn(onlineScope) {
		t.Fatal("Online tab with navidrome_url + octo")
	}
	m.music.nd = nil
	if m.music.scopeOn(onlineScope) || m.music.scopeOn(lidarrScope) || !m.music.scopeOn(0) {
		t.Fatal("tabs without servers")
	}
	m.music.searching = &musicSearch{scope: 4}
	m, _ = m.musicSearchKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.music.searching.scope != 0 {
		t.Fatal("Tab skips Lidarr and Online when off", m.music.searching.scope)
	}
	if !strings.Contains(searchExplain(onlineScope), "☁") {
		t.Fatal("explain")
	}
	if !isOnlineSource(searchSource(onlineScope, "x")) || isOnlineSource(searchSource(0, "x")) {
		t.Fatal("isOnlineSource")
	}
}

func TestOnlineTracksMarkedAndGuarded(t *testing.T) {
	m := onlineShell(t)
	items := m.Model.Visible(ui.Episodes)
	if len(items) != 2 || strings.HasPrefix(items[0].Title, "☁") || !strings.HasPrefix(items[1].Title, "☁ Nix Voor Jou") {
		t.Fatal("☁ marks only the online song", items)
	}
	m = selectTrack(m, 1)
	m.renderMusicDetails()
	for _, key := range []string{"b", "p", "B"} {
		updated, cmd, handled := m.onlineKey(key)
		if !handled || cmd != nil || !strings.Contains(updated.notice, "S saves") {
			t.Fatalf("%s on ☁: %q", key, updated.notice)
		}
	}
	updated, _, handled := m.musicKey(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if !handled || !strings.Contains(updated.notice, "album is not in your library") {
		t.Fatal("o on ☁", updated.notice)
	}
	// S without Deemix configured.
	updated, cmd, _ := m.onlineKey("S")
	if cmd != nil || !strings.Contains(updated.notice, "deemix_url") {
		t.Fatal("S without deemix", updated.notice)
	}
	// S on a library song.
	m = selectTrack(m, 0)
	updated, cmd, _ = m.onlineKey("S")
	if cmd != nil || !strings.Contains(updated.notice, "already in your library") {
		t.Fatal("S on library song", updated.notice)
	}
	// b on a library song falls through to Navidrome.
	if _, _, handled := m.onlineKey("b"); handled {
		t.Fatal("b on a library song is Navidrome's")
	}
}

func TestOnlineSaveQueuesInDeemix(t *testing.T) {
	arl := strings.Repeat("0f", 96)
	var queued []string
	deemixSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.Write([]byte(`{"data":[{"id":5,"title":"Nix Voor Jou","duration":249,"artist":{"name":"Doe Maar"},"album":{"id":77,"title":"Skunk"}}]}`))
		case "/api/connect":
			w.Write([]byte(`{}`))
		case "/api/loginArl":
			w.Write([]byte(`{"status":1}`))
		case "/api/addToQueue":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			u, _ := in["url"].(string)
			queued = append(queued, u)
			w.Write([]byte(`{"result":true}`))
		}
	}))
	defer deemixSrv.Close()
	m := onlineShell(t)
	m.music.deemix = newDeemixState(deemixSrv.URL, arl)
	m.music.deemix.client.DeezerAPI = deemixSrv.URL
	m.music.tracks[1].Album = "Skunk"
	m.s.ctx = context.Background()
	m = selectTrack(m, 1)

	// S first asks Deezer which albums the song is on (none here), then
	// opens the choice: just the song, or (without Lidarr) the album.
	updated, cmd, _ := m.onlineKey("S")
	if cmd == nil || updated.music.spotify != nil && updated.music.spotify.pick != nil {
		t.Fatal("S looks up the albums first")
	}
	updated, _, _ = updated.updateOnline(cmd())
	cmd = nil
	pk := updated.music.spotify.pick
	if cmd != nil || pk == nil || len(pk.options) != 2 ||
		!strings.Contains(pk.options[0].label, "Just this song") || !strings.Contains(pk.options[1].label, "Album «Skunk»") {
		t.Fatalf("choice dialog: %+v", pk)
	}
	if !strings.Contains(pk.heading, "Nix Voor Jou") {
		t.Fatal(pk.heading)
	}
	songPick, cmd := updated.spotifyPickKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !strings.Contains(songPick.notice, "Saving") || songPick.music.spotify.pick != nil {
		t.Fatal("Enter saves the song", songPick.notice)
	}
	msg := cmd()
	saved, ok := msg.(musicSaved)
	if !ok || saved.err != nil || saved.album || len(queued) != 1 || queued[0] != "https://www.deezer.com/track/5" {
		t.Fatalf("saved %+v queued %q", msg, queued)
	}
	after, tick, _ := songPick.updateOnline(saved)
	if tick == nil || !strings.Contains(after.notice, "downloading") {
		t.Fatal("notice + rescan tick", after.notice)
	}

	// Again, the album this time.
	updated, _, _ = m.onlineKey("S")
	updated, _ = updated.spotifyPickKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	albumPick, cmd := updated.spotifyPickKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !strings.Contains(albumPick.notice, "album Skunk") {
		t.Fatal("Enter saves the album", albumPick.notice)
	}
	saved, _ = cmd().(musicSaved)
	if saved.err != nil || !saved.album || len(queued) != 2 || queued[1] != "https://www.deezer.com/album/77" {
		t.Fatalf("album: %+v queued %q", saved, queued)
	}
	after, _, _ = albumPick.updateOnline(saved)
	if !strings.Contains(after.notice, "Album \"Skunk\"") {
		t.Fatal(after.notice)
	}

	failed, _, _ := updated.updateOnline(musicSaved{title: "x", err: context.DeadlineExceeded})
	if !strings.Contains(failed.notice, "failed") {
		t.Fatal(failed.notice)
	}
	if _, cmd, handled := updated.updateOnline(musicSavedRescan{}); !handled || cmd == nil {
		t.Fatal("rescan updates MPD")
	}
}

func TestOnlineSaveWithLidarrOffersReleases(t *testing.T) {
	m := onlineShell(t)
	m.music.tracks[1].Album = "Skunk"
	m = selectTrack(m, 1)
	m.music.deemix = newDeemixState("http://deemix.lan:6595", "x")
	hit := lidarr.AlbumHit{}
	hit.Album.Title, hit.Album.Type, hit.Album.ForeignID = "Skunk", "Album", "f1"
	hit.Artist.Name = "Doe Maar"
	m.showOnlineSave(onlineSaveFound{song: m.music.tracks[1], hits: []lidarr.AlbumHit{hit}})
	pk := m.music.spotify.pick
	if pk == nil || len(pk.options) != 2 || pk.options[0].save == nil || pk.options[1].hit == nil {
		t.Fatalf("song via Deemix + album via Lidarr: %+v", pk)
	}
	// Without Deemix only Lidarr's releases are offered.
	m.music.spotify.pick = nil
	m.music.deemix = nil
	m.showOnlineSave(onlineSaveFound{song: m.music.tracks[1], hits: []lidarr.AlbumHit{hit}})
	if pk := m.music.spotify.pick; pk == nil || len(pk.options) != 1 || pk.options[0].hit == nil {
		t.Fatalf("Lidarr only: %+v", pk)
	}
	// Neither: S says what to set up.
	m.music.spotify.pick = nil
	m.music.lidarr = nil
	if updated, _, _ := m.onlineKey("S"); updated.music.spotify.pick != nil || !strings.Contains(updated.notice, "deemix_url") {
		t.Fatal(updated.notice)
	}
}

func TestNewDeemixState(t *testing.T) {
	if newDeemixState("", "") != nil {
		t.Fatal("off without URL")
	}
	if st := newDeemixState("ftp://x", ""); st == nil || st.err == "" {
		t.Fatal("bad URL keeps an error")
	}
}

func TestNDLookupSkipsOnlineSongs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"subsonic-response":{"status":"ok","searchResult3":{"song":[
			{"id":"o1","title":"Smoorverliefd","artist":"Doe Maar","album":"De Singles","duration":196},
			{"id":"l1","title":"Smoorverliefd","artist":"Doe Maar","album":"De Singles","duration":195,"path":"Doe Maar/x.mp3"}]}}}`))
	}))
	defer srv.Close()
	got, err := ndLookup(context.Background(), subsonic.New(srv.URL, "u", "p"),
		mpd.Song{Title: "Smoorverliefd", Artist: "Doe Maar", Album: "De Singles", Duration: 196})
	if err != nil || got.ID != "l1" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestOnlineSearchFromDialogAsksOcto(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + " " + r.URL.Query().Get("query") + " " + r.URL.Query().Get("songCount")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"subsonic-response":{"status":"ok","searchResult3":{"song":[{"id":"o1","title":"Bestel Mar","artist":"Rowwen Hèze","album":"Boem"}]}}}`))
	}))
	defer srv.Close()
	m := ndTestShell()
	m.music.nd = newND(srv.URL, "u", "p")
	m.music.octo = true
	m.s.ctx = context.Background()
	m.renderMusic()
	m, _, _ = m.musicKey(tea.KeyPressMsg{Code: '/', Text: "/"})
	m.music.searching.scope = onlineScope
	for _, r := range "bestel mar" {
		m, _ = m.musicSearchKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd := m.musicSearchKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter runs the search")
	}
	msg, ok := cmd().(musicTracks)
	if !ok || msg.err != nil || len(msg.tracks) != 1 || !mpd.IsRemote(msg.tracks[0].File) {
		t.Fatalf("online search result %+v", msg)
	}
	if asked != "/rest/search3 bestel mar 50" {
		t.Fatalf("asked %q", asked)
	}
}

func TestOnlineAlbumsInDetailsAndSave(t *testing.T) {
	arl := strings.Repeat("0f", 96)
	var queued []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/search":
			w.Write([]byte(`{"data":[
				{"id":1,"title":"Nix Voor Jou","duration":249,"artist":{"name":"Doe Maar"},"album":{"id":10,"title":"Skunk"}},
				{"id":2,"title":"Nix Voor Jou (Live)","duration":260,"artist":{"name":"Doe Maar"},"album":{"id":11,"title":"Hees Van Ahoy"}},
				{"id":3,"title":"Nix Voor Jou","duration":249,"artist":{"name":"Coverband"},"album":{"id":12,"title":"Covers"}},
				{"id":4,"title":"Nix Voor Jou - Karaoke","duration":249,"artist":{"name":"Doe Maar"},"album":{"id":13,"title":"Karaoke Hits"}}]}`))
		case r.URL.Path == "/album/10/tracks":
			w.Write([]byte(`{"data":[
				{"title":"Pa","duration":200,"track_position":1,"disk_number":1,"artist":{"name":"Doe Maar"}},
				{"title":"Nix Voor Jou","duration":249,"track_position":2,"disk_number":1,"artist":{"name":"Doe Maar"}},
				{"title":"Sinds 1 Dag Of 2","duration":180,"track_position":3,"disk_number":1,"artist":{"name":"Doe Maar"}}]}`))
		case r.URL.Path == "/album/10":
			w.Write([]byte(`{"record_type":"album","release_date":"1982-01-01","nb_tracks":10}`))
		case r.URL.Path == "/album/11":
			w.Write([]byte(`{"record_type":"album","release_date":"2000-01-01","nb_tracks":29}`))
		case r.URL.Path == "/api/connect":
			w.Write([]byte(`{}`))
		case r.URL.Path == "/api/loginArl":
			w.Write([]byte(`{"status":1}`))
		case r.URL.Path == "/api/addToQueue":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			u, _ := in["url"].(string)
			queued = append(queued, u)
			w.Write([]byte(`{"result":true}`))
		}
	}))
	defer srv.Close()
	m := onlineShell(t)
	m.music.deemix = newDeemixState(srv.URL, arl)
	m.music.deemix.client.DeezerAPI = srv.URL
	m.music.albums = []mpd.AlbumRef{{Artist: "Doe Maar", Album: "Skunk"}}
	m.music.tracks[1].Album = "Skunk (Remastered)"
	m.s.ctx = context.Background()
	m = selectTrack(m, 1)

	// Resting on a ☁ song schedules the lookup; a moved cursor cancels it.
	tick := m.onlineAlbumsSync()
	if tick == nil {
		t.Fatal("lookup scheduled")
	}
	due := onlineAlbumsDue{key: onlineAlbumsKey(m.music.tracks[1]), song: m.music.tracks[1]}
	if moved := selectTrack(m, 0); moved.onlineAlbumsFetch(due) != nil {
		t.Fatal("cursor moved: no lookup")
	}
	m, fetch, _ := m.updateOnline(due)
	if fetch == nil || !strings.Contains(m.Model.DetailsText(), "looking up the albums") {
		t.Fatal("lookup runs and Details says so")
	}
	if m.onlineAlbumsSync() != nil || m.onlineAlbumsFetch(due) != nil {
		t.Fatal("asked once per song")
	}
	updated, _, _ := m.updateOnline(fetch())
	text := updated.Model.DetailsText()
	if !strings.Contains(text, "On these albums") || !strings.Contains(text, "✓ Skunk (1982, album, 10 tracks)") ||
		!strings.Contains(text, "· Hees Van Ahoy (2000, live, 29 tracks)") || strings.Contains(text, "Covers") || strings.Contains(text, "Karaoke") {
		t.Fatalf("Details:\n%s", text)
	}
	if strings.Index(text, "✓ Skunk") > strings.Index(text, "Hees Van Ahoy") {
		t.Fatal("studio album before live")
	}
	// The album the stream is from, with its songs and ▶ at this one, above
	// the list of albums.
	if !strings.Contains(text, "\nSkunk (1982, album, 10 tracks)\n  1 Pa  3:20\n▶ 2 Nix Voor Jou  4:09\n  3 Sinds 1 Dag Of 2  3:00\n") ||
		strings.Index(text, "▶ 2 Nix") > strings.Index(text, "On these albums") {
		t.Fatalf("track list:\n%s", text)
	}

	// S now offers the albums from Details right away.
	opened, cmd, _ := updated.onlineKey("S")
	pk := opened.music.spotify.pick
	if cmd != nil || pk == nil || len(pk.options) != 3 || !strings.Contains(pk.options[1].label, "Album «Skunk» (1982, album, 10 tracks)") {
		t.Fatalf("choice: %+v", pk)
	}
	opened.music.spotify.pick.index = 2
	saving, cmd := opened.spotifyPickKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !strings.Contains(saving.notice, "album Hees Van Ahoy") {
		t.Fatal(saving.notice)
	}
	saved, ok := cmd().(musicSaved)
	if !ok || saved.err != nil || !saved.album || len(queued) != 1 || queued[0] != "https://www.deezer.com/album/11" {
		t.Fatalf("saved %+v queued %v", saved, queued)
	}
}

func TestOnlineAlbumsFallback(t *testing.T) {
	m := onlineShell(t)
	s := m.music.tracks[1]
	if m.music.onlineAlbumsText(s) != "" {
		t.Fatal("unknown: plain view")
	}
	m.music.onlineAlbumsMap()[onlineAlbumsKey(s)] = &onlineAlbumsEntry{done: true, err: context.DeadlineExceeded}
	if m.music.onlineAlbumsText(s) != "" {
		t.Fatal("error: plain view")
	}
	m.music.onlineAlbumsMap()[onlineAlbumsKey(s)] = &onlineAlbumsEntry{done: true}
	if m.music.onlineAlbumsText(s) != "" {
		t.Fatal("none found: plain view")
	}
	if m.onlineAlbumsSync() != nil {
		t.Fatal("no Deemix: no lookup")
	}
}
