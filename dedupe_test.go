package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSameSong(t *testing.T) {
	song := func(title string, seconds int) Track { return Track{Title: title, Duration: seconds} }
	base := song("Sơn Tùng M-TP - Chúng Ta Của Tương Lai | OFFICIAL MUSIC VIDEO", 250)
	for _, other := range []Track{
		song("SƠN TÙNG M-TP - Chúng ta của tương lai (Official Audio)", 248),
		song("Sơn Tùng M-TP – Chúng Ta Của Tương Lai [MV] [Lyrics Video] 4K", 253),
	} {
		if !sameSong(base, other) {
			t.Errorf("not matched: %q -> %q", other.Title, songKey(other.Title))
		}
	}
	for _, other := range []Track{
		song("Sơn Tùng M-TP - Chúng Ta Của Tương Lai (Remix)", 250),
		song("Sơn Tùng M-TP - Chúng Ta Của Tương Lai | Live", 250),
		song("Sơn Tùng M-TP - Chúng Ta Của Tương Lai", 300),
		song("Sơn Tùng M-TP - Chúng Ta Của Tương Lai", 0),
		song("Son Tung M-TP - Chung Ta Cua Hien Tai", 250),
	} {
		if sameSong(base, other) {
			t.Errorf("wrongly matched: %q %ds", other.Title, other.Duration)
		}
	}
	if sameSong(song("Intro", 60), song("Intro", 60)) {
		t.Error("a short title is not enough to match")
	}
}

func addPlaylist(t *testing.T, e *Engine, key, entries string) Playlist {
	t.Helper()
	listing(t, `{"title":"`+key+`","entries":[`+entries+`]}`)
	p := Playlist{Key: key, Name: key, Options: defaultOptions()}
	if err := e.store.AddPlaylist(&p); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	return p
}

func audioFiles(e *Engine) int { return len(e.indexFiles()) }

func TestOneCopyAcrossPlaylists(t *testing.T) {
	e := testEngine(t)
	// both are listed before anything is downloaded
	const same = `{"id":"samevideo01","title":"Một bài hát nào đó","duration":200}`
	addPlaylist(t, e, "PL1", same)
	addPlaylist(t, e, "PL2", same)
	for e.next() {
	}
	if n := audioFiles(e); n != 1 {
		t.Fatalf("%d files, want 1", n)
	}

	// another upload of the song (the fake yt-dlp names everything alike)
	addPlaylist(t, e, "PL3", `{"id":"reupload001","title":"Bài Hát & Tôi (Official Audio)","duration":301}`)
	addPlaylist(t, e, "PL4", `{"id":"reupload002","title":"Bài Hát & Tôi","duration":300}`)
	got := byVideo(t, e)
	if got["reupload002"].Status != statusDuplicate {
		// the first upload has not been downloaded yet, so both still wait
		e.next()
		e.next()
		got = byVideo(t, e)
	}
	if got["reupload001"].Status != statusDone || got["reupload002"].Status != statusDuplicate || audioFiles(e) != 2 {
		t.Fatalf("%s %s %d files", got["reupload001"].Status, got["reupload002"].Status, audioFiles(e))
	}

	// asking for it anyway downloads it, and scanning does not undo that
	if err := e.Retry(got["reupload002"].ID); err != nil {
		t.Fatal(err)
	}
	if !e.next() || byVideo(t, e)["reupload002"].Status != statusDone || audioFiles(e) != 3 {
		t.Fatalf("%+v", byVideo(t, e)["reupload002"])
	}

	// deleting a playlist with its files keeps the ones shared with another
	shared := filepath.Join(e.downloads, byVideo(t, e)["samevideo01"].File)
	first, err := e.store.Tracks(`WHERE video_id='samevideo01' ORDER BY playlist_id LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.DeletePlaylist(first[0].PlaylistID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Error("a shared file was deleted")
	}
}

func TestDuplicateComesBackWhenTheSettingIsOff(t *testing.T) {
	e := testEngine(t)
	addPlaylist(t, e, "PL1", `{"id":"original001","title":"Bài Hát & Tôi","duration":200}`)
	e.next()
	p := addPlaylist(t, e, "PL2", `{"id":"reupload001","title":"Bài Hát & Tôi","duration":200}`)
	if got := byVideo(t, e)["reupload001"]; got.Status != statusDuplicate {
		t.Fatalf("%+v", got)
	}
	if err := e.store.SetSetting("skipSimilar", "0"); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if got := byVideo(t, e)["reupload001"]; got.Status != statusPending || got.Error != "" {
		t.Fatalf("%+v", got)
	}
}
