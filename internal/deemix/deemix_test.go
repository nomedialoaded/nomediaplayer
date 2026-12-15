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
