package app

import (
	"context"
	"strings"
	"testing"

	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/subsonic"
)

func TestStreamID(t *testing.T) {
	if streamID(testStream) != "o1" {
		t.Fatal(streamID(testStream))
	}
	if streamID("Doe Maar/x.mp3") != "" || streamID("https://radio.example/live.mp3") != "" {
		t.Fatal("only Subsonic streams have an ID")
	}
}

func TestRadioNeedsOcto(t *testing.T) {
	m := ndTestShell()
	m, cmd := m.toggleRadio()
	if cmd != nil || m.music.radioOn() || !strings.Contains(m.notice, "Octo") {
		t.Fatal("radio off without octo", m.notice)
	}
}

func TestRadioTopUpOnlyNearTheEnd(t *testing.T) {
	m := ndTestShell()
	m.music.octo = true
	m.s.ctx = context.Background()
	m.music.current, m.music.hasCurrent = mpd.Song{Title: "Smoorverliefd", Artist: "Doe Maar"}, true
	m.music.status = mpd.Status{State: "play", SongPos: 0, PlaylistLength: 5}
	m, cmd := m.toggleRadio()
	if !m.music.radioOn() || cmd == nil || !m.music.radio.busy {
		t.Fatal("switching on asks right away")
	}
	if !strings.Contains(m.music.player().Modes, "radio") {
		t.Fatal("player title shows the radio", m.music.player().Modes)
	}
	// While busy, and later with plenty of queue left: no new request.
	if m.radioTopUp(false) != nil {
		t.Fatal("busy")
	}
	m, _, _ = m.updateRadio(radioAdded{seed: songKey("Smoorverliefd", "Doe Maar"), added: []string{radioKey("Stiekem Gedanst", "Toontje Lager")}, n: 1})
	if m.music.radio.busy || !strings.Contains(m.notice, "+1") {
		t.Fatal(m.notice)
	}
	if m.radioTopUp(false) != nil {
		t.Fatal("3 songs still follow")
	}
	// Last-but-one song of a new seed: top up.
	m.music.status = mpd.Status{State: "play", SongPos: 3, PlaylistLength: 5}
	m.music.current = mpd.Song{Title: "De Bom", Artist: "Doe Maar"}
	if m.radioTopUp(false) == nil {
		t.Fatal("near the end: top up")
	}
	m.music.radio.busy = false
	m.music.radio.seed = songKey("De Bom", "Doe Maar")
	if m.radioTopUp(false) != nil {
		t.Fatal("once per song")
	}
	// Paused: wait.
	m.music.radio.seed = ""
	m.music.status.State = "pause"
	if m.radioTopUp(false) != nil {
		t.Fatal("paused")
	}
	m, _ = m.toggleRadio()
	if m.music.radioOn() || m.radioTopUp(true) != nil {
		t.Fatal("off")
	}
}

func TestRadioPickSkipsAndSpreads(t *testing.T) {
	nd := newND(testStreamBase, "u", "p")
	similar := []subsonic.Song{
		{ID: "a1", Title: "Stiekem Gedanst", Artist: "Toontje Lager"},
		{ID: "a2", Title: "Zoals Jij", Artist: "Toontje Lager"},
		{ID: "b1", Title: "Annabel", Artist: "Hans de Booij"},
		{ID: "c1", Title: "De Bom (Remastered)", Artist: "Doe Maar"},
		{ID: "d1", Title: "Schijn 'n Lichtje Op Mij", Artist: "Drukwerk"},
	}
	skip := map[string]bool{radioKey("De Bom", "Doe Maar"): true}
	got, keys := radioPick(context.Background(), nd, nil, similar, skip)
	var titles []string
	for _, s := range got {
		titles = append(titles, s.Title)
		if streamID(s.File) == "" {
			t.Fatal("☁ songs become streams", s.File)
		}
	}
	// First one per artist, then the second Toontje Lager; De Bom was played.
	want := "Stiekem Gedanst|Annabel|Schijn 'n Lichtje Op Mij|Zoals Jij"
	if strings.Join(titles, "|") != want || len(keys) != 4 {
		t.Fatalf("got %q", strings.Join(titles, "|"))
	}
}
