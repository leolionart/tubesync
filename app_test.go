package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeYtDlp = `#!/bin/sh
dir=""; prev=""; last=""
for a in "$@"; do
	[ "$prev" = "--paths" ] && dir="$a"
	[ "$a" = "-J" ] && { cat "$FAKE_LISTING"; exit 0; }
	prev="$a"; last="$a"
done
id="${last##*v=}"
[ "$id" = "failfail000" ] && { echo "ERROR: [youtube] $id: Sign in to confirm" >&2; exit 1; }
case "$id" in deadvideo*) echo "ERROR: [youtube] $id: Video unavailable. This video is not available" >&2; exit 1;; esac
echo 'PROG {"downloaded_bytes":50,"total_bytes":100}'
echo 'POST {"postprocessor":"ExtractAudio"}'
printf audio > "$dir/$id.opus"
printf '{"id":"%s","title":"Bài Hát & Tôi","uploader":"Ca Sĩ","upload_date":"20240102"}' "$id" > "$dir/$id.info.json"
printf image > "$dir/$id.jpg"
`

func testEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(script, []byte(fakeYtDlp), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := openStore(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	downloads := filepath.Join(dir, "music")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	e := newEngine(store, &YtDlp{Path: script, CacheDir: dir}, downloads)
	images := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(images.Close)
	e.thumbHost = images.URL
	return e
}

func listing(t *testing.T, json string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "listing.json")
	if err := os.WriteFile(path, []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LISTING", path)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byVideo(t *testing.T, e *Engine) map[string]Track {
	t.Helper()
	tracks, err := e.store.Tracks("")
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]Track{}
	for _, track := range tracks {
		result[track.VideoID] = track
	}
	return result
}

func TestNames(t *testing.T) {
	for input, want := range map[string]string{
		"Bài Hát Của Tôi":        "bài-hát-của-tôi",
		"  A & B + C -- (live) ": "a-and-b-and-c-live",
		"[MV] Sơn Tùng | M-TP!":  "mv-sơn-tùng-m-tp",
	} {
		if got := titleSlug(input); got != want {
			t.Errorf("titleSlug(%q) = %q, want %q", input, got, want)
		}
	}
	long := strings.Repeat("ấ", 200) + "_dQw4w9WgXcQ_audio-opus.ogg"
	if got := truncateName(long); len(got) > 216 || !strings.HasSuffix(got, "_dQw4w9WgXcQ_audio-opus.ogg") {
		t.Errorf("truncateName kept %d bytes: %q", len(got), got)
	}
	if _, err := fileName("../{key}.{ext}", nameFields{VideoID: "x"}); err == nil {
		t.Error("a template must not leave the folder")
	}
}

func TestParseSource(t *testing.T) {
	for input, want := range map[string]string{
		"https://www.youtube.com/playlist?list=PLabc_123":    "https://www.youtube.com/playlist?list=PLabc_123",
		"music.youtube.com/watch?v=x&list=PLabc&si=tracking": "https://www.youtube.com/playlist?list=PLabc",
		"https://youtube.com/@some.artist":                   "https://www.youtube.com/@some.artist/videos",
	} {
		if _, got, err := parseSource(input); err != nil || got != want {
			t.Errorf("parseSource(%q) = %q, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "--exec=id", "https://example.com/playlist?list=PL1", "https://youtube.com.evil.test/?list=PL1", "https://www.youtube.com/watch?v=abc", "file:///etc/passwd"} {
		if _, got, err := parseSource(input); err == nil {
			t.Errorf("parseSource(%q) accepted as %q", input, got)
		}
	}
}

func TestSyncDownloadsOnlyWhatIsMissing(t *testing.T) {
	e := testEngine(t)
	listing(t, `{"title":"Nhạc","entries":[
		{"id":"newsong0001","title":"Bài Hát & Tôi","duration":200},
		{"id":"havesong001","title":"Đã có","duration":200},
		{"id":"shortclip01","title":"Ngắn","duration":10},
		{"id":"privatesong","title":"[Private video]"}]}`)
	// a file in TubeSync's naming, already on disk
	write(t, filepath.Join(e.downloads, "audio/nhac/2020-01-01_nhac_da-co_havesong001_audio-opus.ogg"), "old")

	options := defaultOptions()
	options.MinSeconds, options.WriteNFO, options.URL = 30, true, "x"
	p := Playlist{Key: "PL1", Name: "Nhạc", Folder: "audio/nhac", Options: options}
	if err := e.store.AddPlaylist(&p); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	got := byVideo(t, e)
	for id, status := range map[string]string{"newsong0001": statusPending, "havesong001": statusDone, "shortclip01": statusFiltered, "privatesong": statusUnavailable} {
		if got[id].Status != status {
			t.Errorf("%s is %s, want %s", id, got[id].Status, status)
		}
	}
	if !e.next() || e.next() {
		t.Fatal("exactly one song should be downloaded")
	}
	song := byVideo(t, e)["newsong0001"]
	want := "audio/nhac/2024-01-02_nhạc_bài-hát-and-tôi_newsong0001_audio-opus.ogg"
	if song.Status != statusDone || song.File != want {
		t.Fatalf("got %s %q (%s)", song.Status, song.File, song.Error)
	}
	stem := filepath.Join(e.downloads, strings.TrimSuffix(want, ".ogg"))
	for _, ext := range []string{".ogg", ".jpg", ".nfo"} {
		if _, err := os.Stat(stem + ext); err != nil {
			t.Error(err)
		}
	}

	// removing from the playlist keeps the file
	listing(t, `{"title":"Nhạc","entries":[{"id":"havesong001","title":"Đã có"}]}`)
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if !byVideo(t, e)["newsong0001"].Removed {
		t.Error("not marked as removed")
	}
	if _, err := os.Stat(stem + ".ogg"); err != nil {
		t.Error("the file was deleted")
	}

	// an empty answer is treated as a failure, not as an emptied playlist
	listing(t, `{"title":"Nhạc","entries":[]}`)
	if err := e.Scan(t.Context(), p.ID); err == nil {
		t.Error("expected an error")
	}
	if byVideo(t, e)["havesong001"].Removed {
		t.Error("songs were dropped after an empty answer")
	}
}

func TestFailureIsRetriedLater(t *testing.T) {
	e := testEngine(t)
	listing(t, `{"title":"Nhạc","entries":[{"id":"failfail000","title":"x"}]}`)
	p := Playlist{Key: "PL1", Name: "PL1", Options: defaultOptions()}
	if err := e.store.AddPlaylist(&p); err != nil {
		t.Fatal(err)
	}
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	e.next()
	song := byVideo(t, e)["failfail000"]
	if song.Status != statusPending || song.RetryAt == 0 || !strings.Contains(song.Error, "Sign in") {
		t.Fatalf("%+v", song)
	}
	if e.next() {
		t.Error("retried without waiting")
	}
	if n, err := e.RetryFailed(0); n != 1 || err != nil || !e.next() {
		t.Error("manual retry did not run")
	}
	if err := e.Skip(song.ID); err != nil || e.next() {
		t.Error("skipped song ran again")
	}
}

// The columns Import reads, as TubeSync creates them.
const tubesyncSchema = `
CREATE TABLE sync_source (uuid char(32), key text, name text, directory text, source_type text, source_resolution text,
	source_acodec text, media_format text, index_schedule integer, download_media bool, filter_text text,
	filter_text_invert bool, filter_seconds integer, filter_seconds_min bool, download_cap integer,
	enable_sponsorblock bool, sponsorblock_categories text, embed_metadata bool, embed_thumbnail bool,
	write_nfo bool, write_json bool, copy_channel_images bool, delete_old_media bool, delete_removed_media bool);
CREATE TABLE sync_media (uuid char(32), source_id char(32), key text, title text, duration integer, published datetime,
	download_date datetime, downloaded bool, skip bool, manual_skip bool, media_file text, metadata text);
CREATE TABLE sync_media_metadata (media_id char(32), value text);
INSERT INTO sync_source VALUES ('s1','PLold','Nhạc Cũ','nhac-cu','p','audio','OPUS',
	'{yyyy_mm_dd}_{source}_{title}_{key}_{format}.{ext}',86400,1,'',0,NULL,1,0,1,'all',0,0,0,0,0,0,0);
INSERT INTO sync_source VALUES ('s2','PLvideo','Phim','phim','p','1080p','OPUS','{key}.{ext}',0,1,'',0,NULL,1,0,0,'',0,0,0,0,0,0,0);
INSERT INTO sync_media VALUES ('m1','s1','oldsong0001','Đã tải',100,'2020-01-01 00:00:00','2020-01-02 10:00:00.123456',1,0,0,'audio/nhac-cu/a_oldsong0001.ogg','');
INSERT INTO sync_media VALUES ('m2','s1','gonefile001','Mất file',100,'2020-01-01 00:00:00','2020-01-02 10:00:00',1,0,0,'audio/nhac-cu/b_gonefile001.ogg','');
INSERT INTO sync_media VALUES ('m3','s1','skipped0001','Bỏ qua',100,'2020-01-01 00:00:00',NULL,0,1,0,'','');
INSERT INTO sync_media VALUES ('m4','s1','waiting0001','Chưa có ngày',100,NULL,NULL,0,1,0,'','');
INSERT INTO sync_media_metadata VALUES ('m1','{"uploader":"Ca Sĩ","upload_date":"20200101"}');
`

func TestImportFromTubeSync(t *testing.T) {
	e := testEngine(t)
	dbPath := filepath.Join(t.TempDir(), "db.sqlite3")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(tubesyncSchema); err != nil {
		t.Fatal(err)
	}
	db.Close()
	write(t, filepath.Join(e.downloads, "audio/nhac-cu/a_oldsong0001.ogg"), "old")

	preview, err := e.Import(dbPath, false)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := e.store.Playlists(); len(list) != 0 || e.Paused() {
		t.Fatal("a preview must change nothing")
	}
	old := preview.Sources[0]
	if old.Name != "Nhạc Cũ" {
		old = preview.Sources[1]
	}
	if old.Done != 1 || old.Missing != 1 || old.Skipped != 1 || old.Pending != 1 {
		t.Fatalf("%+v", old)
	}

	for range 2 { // importing again changes nothing
		if _, err := e.Import(dbPath, true); err != nil {
			t.Fatal(err)
		}
	}
	playlists, _ := e.store.Playlists()
	if len(playlists) != 1 || !e.Paused() {
		t.Fatalf("playlists %d, paused %v", len(playlists), e.Paused())
	}
	p := playlists[0]
	if p.Folder != "audio/nhac-cu" || !p.Options.EmbedCover || p.Options.Interval != 1440 {
		t.Fatalf("%+v", p)
	}
	got := byVideo(t, e)
	if len(got) != 4 || got["oldsong0001"].Uploader != "Ca Sĩ" || got["gonefile001"].Status != statusDone {
		t.Fatalf("%+v", got)
	}

	// the first scan queues only the song which was never downloaded, and new ones
	listing(t, `{"title":"x","entries":[{"id":"oldsong0001","title":"a"},{"id":"gonefile001","title":"b"},
		{"id":"skipped0001","title":"c"},{"id":"waiting0001","title":"d"},{"id":"brandnew001","title":"e"}]}`)
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	queued, _ := e.store.Tracks(`WHERE status=? ORDER BY position`, statusPending)
	if len(queued) != 2 || queued[0].VideoID != "waiting0001" || queued[1].VideoID != "brandnew001" {
		t.Fatalf("queued: %+v", queued)
	}
}

func TestServerProtection(t *testing.T) {
	e := testEngine(t)
	server := httptest.NewServer((&Server{engine: e, user: "admin", password: "secret"}).handler())
	defer server.Close()
	request := func(method, path, password, site string) int {
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader("{}"))
		if password != "" {
			req.SetBasicAuth("admin", password)
		}
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, c := range []struct {
		method, path, password, site string
		want                         int
	}{
		{"GET", "/healthz", "", "", 200},
		{"GET", "/", "", "", 401},
		{"GET", "/api/state", "wrong", "", 401},
		{"GET", "/api/state", "secret", "", 200},
		{"GET", "/", "secret", "", 200},
		{"POST", "/api/sync", "secret", "same-origin", 200},
		{"POST", "/api/sync", "secret", "cross-site", 403},
	} {
		if got := request(c.method, c.path, c.password, c.site); got != c.want {
			t.Errorf("%s %s %q %q = %d, want %d", c.method, c.path, c.password, c.site, got, c.want)
		}
	}
}
