package app

// nml: radio (y, needs octo = true). When the queue is about to run out,
// Octo's getSimilarSongs for the song that plays adds a few more: songs from
// the library as files, songs you don't have as ☁ streams. S saves a ☁ one
// (song or album) while it plays. The radio stays off until y.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/nomedialoaded/nomediaplayer/internal/mpd"
	"github.com/nomedialoaded/nomediaplayer/internal/subsonic"
)

const (
	radioAsk     = 25 // similar songs asked per top-up
	radioAdd     = 5  // added per top-up
	radioLeft    = 1  // top up when at most this many songs follow
	radioTimeout = 30 * time.Second
)

type radioState struct {
	on   bool
	busy bool
	seed string          // songKey of the last seed, to ask once per song
	seen map[string]bool // radioKey of everything the radio added or played
}

type radioAdded struct {
	seed  string
	added []string // radioKey
	n     int
	err   error
}

func radioKey(title, artist string) string {
	return strings.ToLower(strings.TrimSpace(baseTitle(title))) + "\x00" + strings.ToLower(strings.TrimSpace(artist))
}

// streamID: the song ID in a Subsonic stream URL (a ☁ song in the queue).
func streamID(file string) string {
	if !mpd.IsRemote(file) {
		return ""
	}
	u, err := url.Parse(file)
	if err != nil || !strings.HasSuffix(u.Path, "/rest/stream") {
		return ""
	}
	return u.Query().Get("id")
}

func (ms *musicState) radioOn() bool { return ms.radio != nil && ms.radio.on }

// radioLabel for the player title next to shuffle/repeat.
func (ms *musicState) radioLabel() string {
	if ms.radioOn() {
		return "📻 radio"
	}
	return ""
}

func (m libraryShell) toggleRadio() (libraryShell, tea.Cmd) {
	ms := m.music
	if !ms.octo || ms.nd == nil {
		m.notice = "Radio needs Octo (navidrome_url = Octo and octo = true)"
		m.renderStatus()
		return m, nil
	}
	if ms.radio == nil {
		ms.radio = &radioState{seen: map[string]bool{}}
	}
	ms.radio.on = !ms.radio.on
	if !ms.radio.on {
		m.notice = "📻 Radio off · the queue stays as it is"
		m.renderStatus()
		m.renderMusic()
		return m, nil
	}
	ms.radio.seed = ""
	m.notice = "📻 Radio on · similar songs follow what plays (☁ = not yours yet, S saves)"
	m.renderStatus()
	m.renderMusic()
	return m, m.radioTopUp(true)
}

// radioTopUp adds similar songs when the queue is nearly done. force skips
// the "nearly done" check (just switched on).
func (m libraryShell) radioTopUp(force bool) tea.Cmd {
	ms := m.music
	r := ms.radio
	if r == nil || !r.on || r.busy || ms.nd == nil || !ms.hasCurrent {
		return nil
	}
	st := ms.status
	left := st.PlaylistLength - 1 - st.SongPos
	if !force && (st.State != "play" || left > radioLeft) {
		return nil
	}
	cur := ms.current
	seed := songKey(songTitle(cur), songArtist(cur))
	if !force && seed == r.seed {
		return nil // asked for this song already
	}
	r.busy = true
	r.seen[radioKey(songTitle(cur), songArtist(cur))] = true
	skip := map[string]bool{}
	for k := range r.seen {
		skip[k] = true
	}
	for _, q := range ms.queue {
		skip[radioKey(songTitle(q), songArtist(q))] = true
	}
	nd, mc := ms.nd, ms.client
	return work(m.s.ctx, "📻 Finding similar songs…", func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, radioTimeout)
		defer cancel()
		id := streamID(cur.File)
		if id == "" {
			s, err := ndLookup(ctx, nd.client, cur)
			if err != nil {
				return radioAdded{seed: seed, err: fmt.Errorf("%q not found on the server: %w", songTitle(cur), err)}
			}
			id = s.ID
		}
		similar, err := nd.client.SimilarSongs(ctx, id, radioAsk)
		if err != nil {
			return radioAdded{seed: seed, err: err}
		}
		picked, keys := radioPick(ctx, nd, mc, similar, skip)
		if len(picked) == 0 {
			return radioAdded{seed: seed, err: errors.New("no new similar songs for " + songTitle(cur))}
		}
		_, err = mc.AddSongs(ctx, picked...)
		return radioAdded{seed: seed, added: keys, n: len(picked), err: err}
	})
}

// radioPick keeps up to radioAdd new songs, mixing the order a little so
// one artist does not fill the whole top-up.
func radioPick(ctx context.Context, nd *ndState, mc *mpd.Client, similar []subsonic.Song, skip map[string]bool) ([]mpd.Song, []string) {
	var out []mpd.Song
	var keys []string
	artists := map[string]int{}
	for pass := 0; pass < 2 && len(out) < radioAdd; pass++ {
		for _, s := range similar {
			if len(out) == radioAdd {
				break
			}
			k := radioKey(s.Title, s.Artist)
			a := strings.ToLower(s.Artist)
			if skip[k] || (pass == 0 && artists[a] > 0) {
				continue
			}
			song := onlineSong(ctx, nd, mc, s)
			if song.File == "" {
				continue
			}
			skip[k] = true
			artists[a]++
			out = append(out, song)
			keys = append(keys, k)
		}
	}
	return out, keys
}

func (m libraryShell) updateRadio(msg tea.Msg) (libraryShell, tea.Cmd, bool) {
	added, ok := msg.(radioAdded)
	if !ok {
		return m, nil, false
	}
	r := m.music.radio
	if r == nil {
		return m, nil, true
	}
	r.busy = false
	r.seed = added.seed
	for _, k := range added.added {
		r.seen[k] = true
	}
	if !r.on {
		return m, nil, true
	}
	if added.err != nil {
		m.notice = "📻 Radio: " + added.err.Error()
	} else {
		m.notice = fmt.Sprintf("📻 +%d similar songs in the queue", added.n)
	}
	m.renderStatus()
	return m, nil, true
}
