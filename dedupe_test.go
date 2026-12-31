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

// templates without {key}, as imported from TubeSync
func TestTitleOnlyTemplate(t *testing.T) {
	e := testEngine(t)
	options := defaultOptions()
	options.Template, options.LegacyNames = "{title}.{ext}", true
	if err := validateOptions(&options); err != nil {
		t.Fatal(err)
	}
	// the fake yt-dlp gives every video one title; the durations differ
	listing(t, `{"title":"x","entries":[
		{"id":"firstsong01","title":"Bài Hát & Tôi","duration":100},
		{"id":"secondsong1","title":"Bài Hát & Tôi","duration":200}]}`)
	var ids []int64
	for _, key := range []string{"PL1", "PL2"} {
		p := Playlist{Key: key, Name: key, Options: options}
		if err := e.store.AddPlaylist(&p); err != nil {
			t.Fatal(err)
		}
		if err := e.Scan(t.Context(), p.ID); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	for e.next() {
	}
	files := map[int64]map[string]bool{}
	tracks, err := e.store.Tracks("")
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range tracks {
		if track.Status != statusDone {
			t.Fatalf("%+v", track)
		}
		if files[track.PlaylistID] == nil {
			files[track.PlaylistID] = map[string]bool{}
		}
		files[track.PlaylistID][track.File] = true
	}
	// two songs with one title keep a file each, shared by both playlists
	if len(files[ids[0]]) != 2 || len(files[ids[1]]) != 2 || audioFiles(e) != 2 {
		t.Fatalf("%v, %d on disk", files, audioFiles(e))
	}
	if got := e.freeName("audio/x/.ogg", "abc"); got != "audio/x/abc.ogg" {
		t.Error(got)
	}
}

func TestAsideSongsCanBeAskedFor(t *testing.T) {
	e := testEngine(t)
	listing(t, `{"title":"x","entries":[
		{"id":"failfail000","title":"Lỗi","duration":100},
		{"id":"tooshort001","title":"Quá ngắn","duration":10}]}`)
	options := defaultOptions()
	options.MinSeconds, options.Download = 30, false
	p := Playlist{Key: "PL1", Name: "PL1", Options: options}
	if err := e.store.AddPlaylist(&p); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if e.next() {
		t.Fatal("automatic downloads are off")
	}
	// asked for by hand, a filtered song stays queued over a scan and downloads
	if err := e.Retry(byVideo(t, e)["tooshort001"].ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if !e.next() || byVideo(t, e)["tooshort001"].Status != statusDone {
		t.Fatalf("%+v", byVideo(t, e)["tooshort001"])
	}

	// a skipped song remembers why, and the counts follow
	if err := e.Retry(byVideo(t, e)["failfail000"].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.Exec(`UPDATE playlists SET options=json_set(options,'$.download',json('true'))`); err != nil {
		t.Fatal(err)
	}
	e.next()
	if err := e.Skip(byVideo(t, e)["failfail000"].ID); err != nil {
		t.Fatal(err)
	}
	song := byVideo(t, e)["failfail000"]
	counts, err := e.store.AsideCounts()
	if err != nil || song.Status != statusSkipped || song.Error == "" || counts["skipped"] != 1 || counts["filtered"] != 0 {
		t.Fatalf("%+v %v %v", song, counts, err)
	}
	if err := e.Retry(song.ID); err != nil {
		t.Fatal(err)
	}
	if song = byVideo(t, e)["failfail000"]; song.Status != statusPending || song.Error != "" || !song.Meta.Wanted {
		t.Fatalf("%+v", song)
	}
}
