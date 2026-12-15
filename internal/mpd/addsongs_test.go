package mpd

import (
	"context"
	"strings"
	"testing"
)

func TestAddSongsTagsStreams(t *testing.T) {
	addr, got := fakeMPD(t, map[string]string{
		"status": "playlistlength: 3\n",
		"addid":  "Id: 42\n",
	})
	c := New(addr)
	defer c.Close()
	url := "http://octo.lan:5274/rest/stream?id=x&t=secret"
	pos, err := c.AddSongs(context.Background(),
		Song{File: "A/a.mp3"},
		Song{File: url, Title: `Nix "Voor" Jou`, Artist: "Doe Maar"},
		Song{File: "B/b.mp3"})
	if err != nil {
		t.Fatal(err)
	}
	if pos != 3 {
		t.Fatalf("first position = %d, want 3", pos)
	}
	all := strings.Join(*got, "\n")
	for _, want := range []string{
		`add "A/a.mp3"`,
		`addid "` + url + `"`,
		`addtagid 42 title "Nix \"Voor\" Jou"`,
		`addtagid 42 artist "Doe Maar"`,
		`add "B/b.mp3"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "addtagid 42 album") {
		t.Error("empty album must not be tagged")
	}
	if strings.Index(all, `add "A/a.mp3"`) > strings.Index(all, "addid") || strings.Index(all, "addid") > strings.Index(all, `add "B/b.mp3"`) {
		t.Errorf("order not kept:\n%s", all)
	}
}

func TestAddSongsNoID(t *testing.T) {
	addr, _ := fakeMPD(t, map[string]string{"status": "playlistlength: 0\n"})
	c := New(addr)
	defer c.Close()
	if _, err := c.AddSongs(context.Background(), Song{File: "https://x/y"}); err == nil {
		t.Fatal("want an error when addid returns no id")
	}
}

func TestIsRemote(t *testing.T) {
	for file, want := range map[string]bool{"http://a/b": true, "https://a": true, "Artist/x.mp3": false, "": false} {
		if IsRemote(file) != want {
			t.Errorf("IsRemote(%q) != %v", file, want)
		}
	}
}
