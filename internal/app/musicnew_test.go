package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/ui"
)

func TestGroupNewSkipsRescanDay(t *testing.T) {
	var songs []mpd.Song
	add := func(at, artist, album string, n int) {
		for i := 0; i < n; i++ {
			songs = append(songs, mpd.Song{Album: album, AlbumArtist: artist, Added: at})
		}
	}
	add("2026-12-15T16:10:17Z", "Michael Bublé", "It's Time", 3)
	add("2026-12-15T15:51:00Z", "Doe Maar", "Skunk", 2)
	add("2026-12-15T15:50:00Z", "Michael Bublé", "It's Time", 1) // same album, older song
	add("2026-12-04T10:00:00Z", "Jon Bryant", "Candied Tangerines", 4)
	for i := 0; i <= newBulkAlbums; i++ { // a database rebuild on 27-11
		add("2026-11-27T12:00:00Z", "Artist", "Album "+string(rune('A'+i)), 1)
	}
	got := groupNew(songs, 50)
	var names []string
	for _, a := range got {
		names = append(names, a.name)
	}
	if strings.Join(names, "|") != "It's Time|Skunk|Candied Tangerines" || got[0].tracks != 4 {
		t.Fatalf("got %q (%d tracks)", names, got[0].tracks)
	}
	if got[1].source != albumSource(mpd.AlbumRef{Artist: "Doe Maar", Album: "Skunk"}) {
		t.Fatal(got[1].source)
	}
	if len(groupNew(songs, 1)) != 1 {
		t.Fatal("max albums")
	}
}

func TestNewWhen(t *testing.T) {
	now := time.Date(2026, 12, 15, 20, 0, 0, 0, time.Local)
	for at, want := range map[time.Time]string{
		time.Date(2026, 12, 15, 16, 10, 0, 0, time.Local): "16:10",
		time.Date(2026, 12, 13, 9, 0, 0, 0, time.Local):   "Sun  ",
		time.Date(2026, 12, 3, 9, 0, 0, 0, time.Local):    "03 Dec",
		{}: "     ",
	} {
		if got := newWhen(at, now); got != want {
			t.Fatalf("%v: %q, want %q", at, got, want)
		}
	}
}

func TestNewViewFromNavidrome(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/getAlbumList2" || r.URL.Query().Get("type") != "newest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"subsonic-response":{"status":"ok","albumList2":{"album":[
			{"id":"al1","name":"Skunk","artist":"Doe Maar","songCount":12,"created":"2026-12-15T15:51:00Z"},
			{"id":"a1","name":"Continuum","artist":"John Mayer","songCount":12,"created":"2026-11-05T10:00:00Z"}]}}}`))
	}))
	defer srv.Close()
	m := ndTestShell()
	m.music.nd.client = newND(srv.URL, "u", "p").client
	m.s.ctx = context.Background()
	m.music.active = true
	m.renderMusic()
	m, cmd, _ := m.musicKey(keyT())
	if m.music.libView != viewNew || cmd == nil {
		t.Fatal("t opens New and loads it")
	}
	if col := m.Model.Visible(ui.Podcasts); len(col) != 1 || !strings.Contains(col[0].Title, "loading") {
		t.Fatal("loading first", col)
	}
	m, _, _ = m.updateNew(m.musicLoadNew()())
	col := m.Model.Visible(ui.Podcasts)
	if len(col) != 2 || col[0].ID != ndAlbumPfx+"al1" || !strings.Contains(col[0].Title, "Skunk — Doe Maar") {
		t.Fatal("newest first", col)
	}
	// Continuum (a1) is a favourite in ndTestShell.
	if !strings.HasPrefix(col[1].Title, "★ ") || strings.HasPrefix(col[0].Title, "★") {
		t.Fatal("favourite mark", col)
	}
	m.music.source = ndAlbumPfx + "al1"
	if m.music.sourceLabel() != "Skunk" {
		t.Fatal(m.music.sourceLabel())
	}
	m, _, _ = m.updateNew(musicNew{err: context.DeadlineExceeded})
	if col := m.Model.Visible(ui.Podcasts); !strings.Contains(col[0].Title, "⚠") {
		t.Fatal("error shown", col)
	}
}

func keyT() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 't', Text: "t"} }
