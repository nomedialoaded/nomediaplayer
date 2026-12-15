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
	"strconv"
	"strings"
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
