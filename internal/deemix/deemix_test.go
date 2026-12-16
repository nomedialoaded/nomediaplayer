package deemix

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func deezer(t *testing.T, data string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"data":` + data + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFindTrackPicksBestMatch(t *testing.T) {
	srv := deezer(t, `[
		{"id":1,"title":"Smoorverliefd (Live)","duration":265,"artist":{"name":"Doe Maar"},"album":{"title":"Live"}},
		{"id":2,"title":"Smoorverliefd","duration":197,"artist":{"name":"Cover Band"},"album":{"title":"Covers"}},
		{"id":3,"title":"Smoorverliefd","duration":196,"artist":{"name":"Doe Maar"},"album":{"title":"De Singles"}},
		{"id":4,"title":"Nix Voor Jou","duration":249,"artist":{"name":"Doe Maar"},"album":{"title":"X"}}]`)
	c, _ := New("http://deemix.lan:6595")
	c.DeezerAPI = srv.URL
	got, err := c.FindTrack(context.Background(), "Doe Maar", "Smoorverliefd", 197)
	if err != nil || got.ID != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got.Link() != "https://www.deezer.com/track/3" {
		t.Fatal(got.Link())
	}
}

func TestFindTrackAccentsAndNotFound(t *testing.T) {
	srv := deezer(t, `[{"id":9,"title":"Bestel Mar","duration":200,"artist":{"name":"Rowwen Hèze"},"album":{"title":"A"}}]`)
	c, _ := New("http://deemix.lan:6595")
	c.DeezerAPI = srv.URL
	if got, err := c.FindTrack(context.Background(), "Rowwen Heze", "Bestel mar", 0); err != nil || got.ID != 9 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := c.FindTrack(context.Background(), "Rowwen Heze", "Iets Anders", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := c.FindTrack(context.Background(), "x", " ", 0); err == nil {
		t.Fatal("want an error without a title")
	}
}

func fakeDeemix(t *testing.T, loginStatus int, result bool, errid string) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/connect":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "s1", Path: "/"})
			w.Write([]byte(`{}`))
		case "/api/loginArl":
			var in map[string]string
			json.NewDecoder(r.Body).Decode(&in)
			if in["arl"] != "abc" {
				t.Errorf("arl %q", in["arl"])
			}
			json.NewEncoder(w).Encode(map[string]int{"status": loginStatus})
		case "/api/addToQueue":
			if c, err := r.Cookie("sid"); err != nil || c.Value != "s1" {
				t.Error("session cookie not kept")
			}
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["url"] != "https://www.deezer.com/track/7" || in["bitrate"] != nil {
				t.Errorf("queue body %v", in)
			}
			json.NewEncoder(w).Encode(map[string]any{"result": result, "errid": errid})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestQueue(t *testing.T) {
	srv, calls := fakeDeemix(t, 1, true, "")
	c, _ := New(srv.URL)
	if err := c.Queue(context.Background(), " abc ", Track{ID: 7}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*calls, ",") != "GET /api/connect,POST /api/loginArl,POST /api/addToQueue" {
		t.Fatal(*calls)
	}
}

func TestQueueErrors(t *testing.T) {
	srv, _ := fakeDeemix(t, 0, false, "")
	c, _ := New(srv.URL)
	if err := c.Queue(context.Background(), "abc", Track{ID: 7}); !errors.Is(err, ErrLogin) || strings.Contains(err.Error(), "abc") {
		t.Fatalf("want ErrLogin without the ARL, got %v", err)
	}
	srv2, _ := fakeDeemix(t, 1, false, "CantStream")
	c2, _ := New(srv2.URL)
	if err := c2.Queue(context.Background(), "abc", Track{ID: 7}); err == nil || !strings.Contains(err.Error(), "CantStream") {
		t.Fatalf("got %v", err)
	}
	if err := c2.Queue(context.Background(), "", Track{ID: 7}); err == nil {
		t.Fatal("want an error without ARL")
	}
}

func TestNew(t *testing.T) {
	if c, err := New(" "); c != nil || err != nil {
		t.Fatal("empty URL means off")
	}
	if _, err := New("ftp://x"); err == nil {
		t.Fatal("want an error for a bad URL")
	}
	if _, err := New("http://user:pw@host"); err == nil {
		t.Fatal("want an error for credentials in the URL")
	}
}

func TestUnreachable(t *testing.T) {
	c, _ := New("http://127.0.0.1:1")
	if err := c.Queue(context.Background(), "abc", Track{ID: 1}); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("got %v", err)
	}
	c.DeezerAPI = "http://127.0.0.1:1"
	if _, err := c.FindTrack(context.Background(), "a", "b", 0); err == nil {
		t.Fatal("want an error")
	}
}

func TestAlbumsFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.Write([]byte(`{"data":[
				{"id":1,"title":"Go Your Own Way (Live)","artist":{"name":"Fleetwood Mac"},"album":{"id":30,"title":"The Dance"}},
				{"id":2,"title":"Go Your Own Way","artist":{"name":"Fleetwood Mac"},"album":{"id":20,"title":"Greatest Hits"}},
				{"id":3,"title":"Go Your Own Way (2004 Remaster)","artist":{"name":"Fleetwood Mac"},"album":{"id":10,"title":"Rumours"}},
				{"id":4,"title":"Go Your Own Way","artist":{"name":"Fleetwood Mac"},"album":{"id":40,"title":"Go Your Own Way"}},
				{"id":5,"title":"Go Your Own Way","artist":{"name":"Someone Else"},"album":{"id":50,"title":"Covers"}},
				{"id":6,"title":"Dreams","artist":{"name":"Fleetwood Mac"},"album":{"id":10,"title":"Rumours"}},
				{"id":7,"title":"Go Your Own Way","artist":{"name":"Fleetwood Mac"},"album":{"id":10,"title":"Rumours"}},
				{"id":8,"title":"Go Your Own Way","artist":{"name":"Fleetwood Mac"},"album":{"id":60,"title":"Unknown"}}]}`))
		case "/album/10":
			w.Write([]byte(`{"record_type":"album","release_date":"1977-02-04","nb_tracks":11}`))
		case "/album/20":
			w.Write([]byte(`{"record_type":"compile","release_date":"1988-11-21","nb_tracks":16}`))
		case "/album/30":
			w.Write([]byte(`{"record_type":"album","release_date":"1997-08-19","nb_tracks":17}`))
		case "/album/40":
			w.Write([]byte(`{"record_type":"single","release_date":"0000-00-00","nb_tracks":2}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := New("http://deemix.lan:6595")
	c.DeezerAPI = srv.URL
	got, err := c.AlbumsFor(context.Background(), "Fleetwood Mac", "Go Your Own Way", 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Title+"/"+a.Kind()+"/"+a.Year)
	}
	want := "Rumours/album/1977,Unknown/album/,Go Your Own Way/single/,Greatest Hits/compilation/1988,The Dance/live/1997"
	if strings.Join(names, ",") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(names, ","), want)
	}
	if got[0].Tracks != 11 || got[0].Link() != "https://www.deezer.com/album/10" {
		t.Fatal(got[0])
	}
	if two, _ := c.AlbumsFor(context.Background(), "Fleetwood Mac", "Go Your Own Way", 2); len(two) != 2 {
		t.Fatal("limit")
	}
	if _, err := c.AlbumsFor(context.Background(), "x", " ", 0); err == nil {
		t.Fatal("want an error without a title")
	}
	if (Album{Type: "ep"}).Kind() != "EP" || (Album{}).Kind() != "album" {
		t.Fatal("Kind")
	}
}

func TestAlbumTracksAndMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/album/7/tracks":
			w.Write([]byte(`{"data":[{"title":"A","duration":60,"track_position":1,"disk_number":1,"artist":{"name":"X"}},
				{"title":"B","duration":61,"track_position":0,"disk_number":2,"artist":{"name":"X"}}]}`))
		case "/album/8/tracks":
			w.Write([]byte(`{"error":{"message":"no data"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := New("http://deemix.lan:6595")
	c.DeezerAPI = srv.URL
	got, err := c.AlbumTracks(context.Background(), 7)
	if err != nil || len(got) != 2 || got[1].Position != 2 || got[1].Disc != 2 || got[0].Duration != 60 {
		t.Fatal(got, err)
	}
	if _, err := c.AlbumTracks(context.Background(), 8); err == nil {
		t.Fatal("Deezer error")
	}
	if _, err := c.AlbumTracks(context.Background(), 9); err == nil {
		t.Fatal("404")
	}
	al := []Album{{Title: "Rumours"}, {Title: "Greatest Hits"}}
	if MatchAlbum(al, "greatest hits (remastered)") != 1 || MatchAlbum(al, "Tusk") != -1 || MatchAlbum(al, "") != -1 {
		t.Fatal("MatchAlbum")
	}
	if !SameTitle("Go Your Own Way - 2004 Remaster", "go your own way") {
		t.Fatal("SameTitle")
	}
}
