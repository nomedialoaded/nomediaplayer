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

	// S opens the choice: just the song, or (without Lidarr) the album.
	updated, cmd, _ := m.onlineKey("S")
	pk := updated.music.spotify.pick
	if cmd != nil || pk == nil || len(pk.options) != 2 ||
		!strings.Contains(pk.options[0].label, "Just this song") || !strings.Contains(pk.options[1].label, "Whole album «Skunk»") {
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
