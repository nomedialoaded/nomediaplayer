package subsonic

import (
	"net/url"
	"strings"
	"testing"
)

func TestStreamURLAndOnline(t *testing.T) {
	c := New("http://octo.lan:5274/", "root", "pw")
	raw, err := c.StreamURL("abc")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "http://octo.lan:5274/rest/stream?") || strings.Contains(raw, "pw") {
		t.Fatalf("bad stream URL %q", raw)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if q.Get("id") != "abc" || q.Get("u") != "root" || q.Get("t") == "" || q.Get("s") == "" || q.Get("f") != "" {
		t.Fatalf("query %v", q)
	}
	if !(Song{ID: "x"}).Online() || (Song{ID: "x", Path: "a/b.mp3"}).Online() || (Song{}).Online() {
		t.Fatal("Online() wrong")
	}
}
