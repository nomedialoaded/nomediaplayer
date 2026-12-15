package subsonic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSimilarSongs(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + " " + r.URL.Query().Get("id") + " " + r.URL.Query().Get("count")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"subsonic-response":{"status":"ok","similarSongs":{"song":[
			{"id":"o1","title":"Stiekem Gedanst","artist":"Toontje Lager"},
			{"id":"l1","title":"De Bom","artist":"Doe Maar","path":"Doe Maar/x.mp3"}]}}}`))
	}))
	defer srv.Close()
	got, err := New(srv.URL, "u", "p").SimilarSongs(context.Background(), "s1", 25)
	if err != nil || len(got) != 2 || !got[0].Online() || got[1].Online() {
		t.Fatalf("got %+v, %v", got, err)
	}
	if asked != "/rest/getSimilarSongs s1 25" {
		t.Fatal(asked)
	}
}
