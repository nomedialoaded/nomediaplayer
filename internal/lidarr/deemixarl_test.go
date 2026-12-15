package lidarr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeemixARL(t *testing.T) {
	arl := strings.Repeat("ab12", 48)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/downloadclient":
			w.Write([]byte(`[{"implementation":"Sabnzbd","fields":[{"name":"arl","value":"` + arl + `"}]},{"implementation":"Deemix","fields":[{"name":"arl","value":"********"}]}]`))
		case "/api/v1/indexer":
			w.Write([]byte(`[{"implementation":"Deemix","fields":[{"name":"host","value":"x"},{"name":"arl","value":"` + arl + `"}]}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "key")
	got, err := c.DeemixARL(context.Background())
	if err != nil || got != arl {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestDeemixARLMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "key")
	if _, err := c.DeemixARL(context.Background()); err == nil {
		t.Fatal("want an error without a Deemix ARL")
	}
}
