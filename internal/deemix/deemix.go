// Package deemix saves single songs to the library through a Deemix server
// (nml fork): Deezer's public search API finds the track (no account), then
// Deemix logs in with the Deezer ARL and downloads it at its own bitrate
// setting into the music folder. The ARL travels only in a POST body and
// never appears in errors.
package deemix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DeezerAPI is Deezer's public API (search needs no key).
const DeezerAPI = "https://api.deezer.com"

// Track is one Deezer search hit.
type Track struct {
	ID       int64
	Title    string
	Artist   string
	Album    string
	AlbumID  int64
	Duration int
}

// Link is the Deezer address Deemix downloads.
func (t Track) Link() string { return "https://www.deezer.com/track/" + strconv.FormatInt(t.ID, 10) }

// AlbumLink is the Deezer address of the track's whole album ("" = unknown).
func (t Track) AlbumLink() string {
	if t.AlbumID <= 0 {
		return ""
	}
	return "https://www.deezer.com/album/" + strconv.FormatInt(t.AlbumID, 10)
}

type Client struct {
	base      string
	DeezerAPI string
	HTTP      *http.Client
}

// New checks the address; an empty URL means Deemix is off (nil).
func New(address string) (*Client, error) {
	address = strings.TrimRight(strings.TrimSpace(address), "/")
	if address == "" {
		return nil, nil
	}
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("deemix_url must be http(s)://host:port")
	}
	return &Client{base: address, DeezerAPI: DeezerAPI, HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

// ErrNotFound: Deezer has no track that matches well enough.
var ErrNotFound = errors.New("not found on Deezer")

// FindTrack asks Deezer for artist + title and returns the closest match:
// same title (ignoring case, accents and "(Remastered)"-style suffixes),
// then the artist, then the length nearest to seconds (0 = unknown).
func (c *Client) FindTrack(ctx context.Context, artist, title string, seconds float64) (Track, error) {
	if strings.TrimSpace(title) == "" {
		return Track{}, errors.New("track without a title")
	}
	queries := []string{fmt.Sprintf("artist:%q track:%q", artist, title), artist + " " + title}
	if strings.TrimSpace(artist) == "" {
		queries = []string{title}
	}
	for _, q := range queries {
		hits, err := c.search(ctx, q)
		if err != nil {
			return Track{}, err
		}
		if best, ok := pick(hits, artist, title, seconds); ok {
			return best, nil
		}
	}
	return Track{}, ErrNotFound
}

func (c *Client) search(ctx context.Context, q string) ([]Track, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.DeezerAPI+"/search?limit=25&q="+url.QueryEscape(q), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("Deezer unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Deezer search: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Data []struct {
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			Duration int    `json:"duration"`
			Artist   struct {
				Name string `json:"name"`
			} `json:"artist"`
			Album struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
			} `json:"album"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("Deezer search: %w", err)
	}
	if body.Error != nil {
		return nil, fmt.Errorf("Deezer search: %s", body.Error.Message)
	}
	out := make([]Track, 0, len(body.Data))
	for _, d := range body.Data {
		out = append(out, Track{ID: d.ID, Title: d.Title, Artist: d.Artist.Name, Album: d.Album.Title, AlbumID: d.Album.ID, Duration: d.Duration})
	}
	return out, nil
}

// pick scores the hits; a title match is required.
func pick(hits []Track, artist, title string, seconds float64) (Track, bool) {
	want, wantArtist := norm(title), norm(artist)
	best, bestScore := Track{}, -1
	for _, h := range hits {
		got := norm(h.Title)
		score := 0
		switch {
		case got == want:
			score = 10
		case norm(stripSuffix(h.Title)) == norm(stripSuffix(title)):
			score = 7
		default:
			continue
		}
		if a := norm(h.Artist); wantArtist != "" && (a == wantArtist || strings.Contains(a, wantArtist) || strings.Contains(wantArtist, a)) {
			score += 5
		}
		if seconds > 0 && h.Duration > 0 {
			if d := math.Abs(float64(h.Duration) - seconds); d <= 3 {
				score += 3
			} else if d <= 10 {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = h, score
		}
	}
	return best, bestScore >= 0
}

// stripSuffix drops a trailing "(…)" or " - …" part such as "(Remastered)".
func stripSuffix(s string) string {
	if i := strings.IndexAny(s, "(["); i > 0 {
		s = s[:i]
	}
	if i := strings.Index(s, " - "); i > 0 {
		s = s[:i]
	}
	return s
}

func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(fold(r))
		}
	}
	return b.String()
}

// fold maps common accented letters to their base letter (Hèze → heze).
func fold(r rune) rune {
	const from, to = "àáâãäåèéêëìíîïòóôõöùúûüýÿñç", "aaaaaaeeeeiiiiooooouuuuyync"
	if i := strings.IndexRune(from, r); i >= 0 {
		return []rune(to)[len([]rune(from[:i]))]
	}
	return r
}

// Login status codes of Deemix's /api/loginArl.
const (
	loginSuccess       = 1
	loginAlreadyLogged = 2
	loginForced        = 3
)

// ErrLogin: Deezer refused the ARL (usually expired: get a new one).
var ErrLogin = errors.New("Deemix could not log in to Deezer (ARL expired? set a new one in Lidarr)")

// Queue logs in with arl in a fresh session and puts the track in the Deemix
// download queue; Deemix uses its own bitrate and folder settings.
func (c *Client) Queue(ctx context.Context, arl string, t Track) error {
	return c.QueueLink(ctx, arl, t.Link())
}

// QueueAlbum queues the track's whole album (same login as Queue).
func (c *Client) QueueAlbum(ctx context.Context, arl string, t Track) error {
	link := t.AlbumLink()
	if link == "" {
		return errors.New("Deezer did not say which album this track is on")
	}
	return c.QueueLink(ctx, arl, link)
}

// QueueLink queues a Deezer track or album address.
func (c *Client) QueueLink(ctx context.Context, arl, link string) error {
	if strings.TrimSpace(arl) == "" {
		return errors.New("no Deezer ARL (Lidarr's Deemix settings or deemix_arl)")
	}
	jar, _ := cookiejar.New(nil)
	hc := *c.HTTP
	hc.Jar = jar
	if _, err := c.post(ctx, &hc, http.MethodGet, "/api/connect", nil); err != nil {
		return err
	}
	var login struct {
		Status int `json:"status"`
	}
	data, err := c.post(ctx, &hc, http.MethodPost, "/api/loginArl", map[string]any{"arl": strings.TrimSpace(arl)})
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &login) != nil {
		return errors.New("Deemix: unexpected login answer")
	}
	if login.Status != loginSuccess && login.Status != loginAlreadyLogged && login.Status != loginForced {
		return ErrLogin
	}
	data, err = c.post(ctx, &hc, http.MethodPost, "/api/addToQueue", map[string]any{"url": link, "bitrate": nil})
	if err != nil {
		return err
	}
	var added struct {
		Result bool   `json:"result"`
		ErrID  string `json:"errid"`
	}
	if json.Unmarshal(data, &added) != nil {
		return errors.New("Deemix: unexpected queue answer")
	}
	if !added.Result {
		if added.ErrID == "NotLoggedIn" {
			return ErrLogin
		}
		return fmt.Errorf("Deemix refused it (%s)", added.ErrID)
	}
	return nil
}

func (c *Client) post(ctx context.Context, hc *http.Client, method, path string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Deemix unreachable (%s)", hostOf(c.base))
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("Deemix %s: HTTP %d", path, resp.StatusCode)
	}
	return data, nil
}

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil {
		return u.Host
	}
	return base
}

// Album is one Deezer album a song appears on.
type Album struct {
	ID     int64
	Title  string
	Type   string // album, single, ep, compile (Deezer's record_type)
	Year   string
	Tracks int
	Live   bool
}

// Link is the Deezer address Deemix downloads for the whole album.
func (a Album) Link() string { return "https://www.deezer.com/album/" + strconv.FormatInt(a.ID, 10) }

// Kind is a short label: album, single, EP, compilation or live.
func (a Album) Kind() string {
	switch {
	case a.Live:
		return "live"
	case a.Type == "compile":
		return "compilation"
	case a.Type == "ep":
		return "EP"
	case a.Type == "":
		return "album"
	}
	return a.Type
}

func (a Album) rank() int {
	switch {
	case a.Live:
		return 3
	case a.Type == "compile":
		return 2
	case a.Type == "single" || a.Type == "ep":
		return 1
	}
	return 0
}

var liveWord = regexp.MustCompile(`(?i)\blive\b`)

// AlbumsFor lists the albums a song appears on by the same artist (covers by
// others and karaoke left out), at most limit: studio albums first, then
// singles and EPs, compilations, live; oldest first within each. Type, year
// and track count come from one album lookup each; a failed lookup keeps the
// album with what the search said.
func (c *Client) AlbumsFor(ctx context.Context, artist, title string, limit int) ([]Album, error) {
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("track without a title")
	}
	hits, err := c.search(ctx, strings.TrimSpace(artist+" "+title))
	if err != nil {
		return nil, err
	}
	wantTitle, wantArtist := norm(stripSuffix(title)), norm(artist)
	seen := map[int64]bool{}
	var out []Album
	for _, h := range hits {
		if h.AlbumID <= 0 || seen[h.AlbumID] || norm(stripSuffix(h.Title)) != wantTitle {
			continue
		}
		if a := norm(h.Artist); wantArtist != "" && a != wantArtist && !strings.Contains(a, wantArtist) && !strings.Contains(wantArtist, a) {
			continue
		}
		if strings.Contains(strings.ToLower(h.Title+" "+h.Album), "karaoke") {
			continue
		}
		seen[h.AlbumID] = true
		out = append(out, Album{ID: h.AlbumID, Title: h.Album, Live: liveWord.MatchString(h.Title) || liveWord.MatchString(h.Album)})
	}
	if len(out) > 12 {
		out = out[:12] // details for at most 12; the rest is rarely useful
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range out {
		wg.Add(1)
		go func(a *Album) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c.albumDetails(ctx, a)
		}(&out[i])
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := out[i].rank(), out[j].rank(); ri != rj {
			return ri < rj
		}
		yi, yj := out[i].Year, out[j].Year
		if yi == "" || yj == "" {
			return yi != "" && yj == ""
		}
		return yi < yj
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (c *Client) albumDetails(ctx context.Context, a *Album) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.DeezerAPI+"/album/"+strconv.FormatInt(a.ID, 10), nil)
	if err != nil {
		return
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var body struct {
		RecordType  string `json:"record_type"`
		ReleaseDate string `json:"release_date"`
		Tracks      int    `json:"nb_tracks"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil {
		return
	}
	a.Type, a.Tracks = body.RecordType, body.Tracks
	if len(body.ReleaseDate) >= 4 && body.ReleaseDate[:4] != "0000" {
		a.Year = body.ReleaseDate[:4]
	}
}

// AlbumTrack is one song on a Deezer album.
type AlbumTrack struct {
	Disc, Position int
	Title, Artist  string
	Duration       float64
}

// AlbumTracks lists the songs on a Deezer album in album order.
func (c *Client) AlbumTracks(ctx context.Context, id int64) ([]AlbumTrack, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.DeezerAPI+"/album/"+strconv.FormatInt(id, 10)+"/tracks?limit=200", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Deezer album tracks: %s", resp.Status)
	}
	var body struct {
		Data []struct {
			Title    string  `json:"title"`
			Duration float64 `json:"duration"`
			Position int     `json:"track_position"`
			Disc     int     `json:"disk_number"`
			Artist   struct {
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, err
	}
	if body.Error != nil {
		return nil, errors.New("Deezer: " + body.Error.Message)
	}
	out := make([]AlbumTrack, 0, len(body.Data))
	for i, d := range body.Data {
		pos := d.Position
		if pos <= 0 {
			pos = i + 1
		}
		out = append(out, AlbumTrack{Disc: max(1, d.Disc), Position: pos, Title: d.Title, Artist: d.Artist.Name, Duration: d.Duration})
	}
	return out, nil
}

// MatchAlbum is the index of the album named title in albums (ignoring case,
// accents and suffixes like "(Remastered)"), or -1.
func MatchAlbum(albums []Album, title string) int {
	want := norm(stripSuffix(title))
	if want == "" {
		return -1
	}
	for i, a := range albums {
		if norm(stripSuffix(a.Title)) == want {
			return i
		}
	}
	return -1
}

// SameTitle: two song titles name the same song (case, accents, suffixes).
func SameTitle(a, b string) bool { return norm(stripSuffix(a)) == norm(stripSuffix(b)) }
