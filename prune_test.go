package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func entries(ids ...string) string {
	var list []string
	for i, id := range ids {
		list = append(list, fmt.Sprintf(`{"id":"%s","title":"Bài số %s","duration":%d}`, id, id, 100+i*20))
	}
	return strings.Join(list, ",")
}

func scanAs(t *testing.T, e *Engine, p Playlist, count int, ids ...string) error {
	t.Helper()
	listing(t, fmt.Sprintf(`{"title":"x","playlist_count":%d,"entries":[%s]}`, count, entries(ids...)))
	return e.Scan(t.Context(), p.ID)
}

func pruneEngine(t *testing.T, ids ...string) (*Engine, Playlist) {
	t.Helper()
	e := testEngine(t)
	if err := e.store.SetSetting("skipSimilar", "0"); err != nil {
		t.Fatal(err)
	}
	p := addPlaylist(t, e, "PL1", entries(ids...))
	for e.next() {
	}
	if audioFiles(e) != len(ids) {
		t.Fatalf("%d files", audioFiles(e))
	}
	return e, p
}

func TestRemovedSongsAreDeleted(t *testing.T) {
	e, p := pruneEngine(t, "songnumber1", "songnumber2", "songnumber3")
	file := byVideo(t, e)["songnumber3"].File

	// off by default
	if err := scanAs(t, e, p, 2, "songnumber1", "songnumber2"); err != nil {
		t.Fatal(err)
	}
	if audioFiles(e) != 3 {
		t.Fatal("deleted although the setting is off")
	}
	if err := e.DeleteTrack(byVideo(t, e)["songnumber1"].ID); err == nil {
		t.Error("deleted a song which is in the playlist")
	}
	if err := e.store.SetSetting("deleteRemoved", "1"); err != nil {
		t.Fatal(err)
	}
	if err := scanAs(t, e, p, 2, "songnumber1", "songnumber2"); err != nil {
		t.Fatal(err)
	}
	if _, known := byVideo(t, e)["songnumber3"]; known || audioFiles(e) != 2 || !strings.Contains(e.notices[p.ID], "Đã xoá 1 bài") {
		t.Fatalf("%d files, %q", audioFiles(e), e.notices[p.ID])
	}
	// the song and its cover are in the trash, until it is emptied
	stem := strings.TrimSuffix(filepath.Join(e.downloads, trashFolder, "*", file), ".ogg")
	inTrash := func() int { found, _ := filepath.Glob(stem + ".*"); return len(found) }
	if inTrash() != 2 {
		t.Fatalf("%d files in the trash", inTrash())
	}
	write(t, filepath.Join(e.downloads, trashFolder, "mine", "x.ogg"), "x")
	e.emptyTrash(time.Now().AddDate(0, 0, 29))
	if inTrash() != 2 {
		t.Error("emptied too early")
	}
	e.emptyTrash(time.Now().AddDate(0, 0, 31))
	if _, err := os.Stat(filepath.Join(e.downloads, trashFolder, "mine", "x.ogg")); err != nil || inTrash() != 0 {
		t.Error("the trash was not emptied properly")
	}
}

func TestNothingIsDeletedAfterABadAnswer(t *testing.T) {
	ids := []string{"songnumber1", "songnumber2", "songnumber3"}
	e, p := pruneEngine(t, ids...)
	if err := e.store.SetSetting("deleteRemoved", "1"); err != nil {
		t.Fatal(err)
	}
	check := func(what string) {
		t.Helper()
		if audioFiles(e) != 3 || byVideo(t, e)["songnumber3"].Status != statusDone {
			t.Fatalf("%s: a song was deleted", what)
		}
	}
	// an empty list, a cut off one, and yt-dlp failing
	if err := scanAs(t, e, p, 0); err == nil {
		t.Error("an empty answer was accepted")
	}
	check("empty")
	if err := scanAs(t, e, p, 3, ids[:2]...); err != nil {
		t.Fatal(err)
	}
	check("cut off")
	if byVideo(t, e)["songnumber3"].Removed {
		t.Error("marked as removed from a cut off list")
	}
	t.Setenv("FAKE_LISTING", filepath.Join(t.TempDir(), "nothing"))
	if err := e.Scan(t.Context(), p.ID); err == nil {
		t.Error("expected an error")
	}
	check("failed")

	// the first answer lacks a song, the second one has it or fails
	gone := byVideo(t, e)["songnumber3"]
	gone.Removed = true
	if err := e.store.SaveTrack(&gone); err != nil {
		t.Fatal(err)
	}
	var short Listing
	short.Entries = []Entry{{ID: ids[0]}, {ID: ids[1]}}
	if _, err := e.prune(t.Context(), p, short); err != nil {
		t.Fatal(err)
	}
	check("second answer failed")
	listing(t, `{"entries":[`+entries(ids...)+`]}`)
	if _, err := e.prune(t.Context(), p, short); err != nil {
		t.Fatal(err)
	}
	check("second answer has it")
}

func TestManySongsGoneAtOnceAreKept(t *testing.T) {
	var ids []string
	for i := range 15 {
		ids = append(ids, fmt.Sprintf("songnumber%02d", i))
	}
	e, p := pruneEngine(t, ids...)
	if err := e.store.SetSetting("deleteRemoved", "1"); err != nil {
		t.Fatal(err)
	}
	if err := scanAs(t, e, p, 3, ids[:3]...); err != nil {
		t.Fatal(err)
	}
	if audioFiles(e) != 15 || !strings.Contains(e.notices[p.ID], "12 bài") {
		t.Fatalf("%d files, %q", audioFiles(e), e.notices[p.ID])
	}
}

func TestDeletingKeepsWhatOthersUse(t *testing.T) {
	e := testEngine(t)
	const song = `{"id":"samevideo01","title":"Bài Hát & Tôi","duration":200}`
	first := addPlaylist(t, e, "PL1", song+`,`+entries("otherone001"))
	for e.next() {
	}
	addPlaylist(t, e, "PL2", song) // shares the file
	again := addPlaylist(t, e, "PL3", `{"id":"reupload001","title":"Bài Hát & Tôi","duration":201}`)
	if byVideo(t, e)["reupload001"].Status != statusDuplicate {
		t.Fatalf("%+v", byVideo(t, e)["reupload001"])
	}
	if err := e.store.SetSetting("deleteRemoved", "1"); err != nil {
		t.Fatal(err)
	}
	if err := scanAs(t, e, first, 1, "otherone001"); err != nil {
		t.Fatal(err)
	}
	// PL2 has the song, and PL3 left its copy out because of it
	tracks, err := e.store.Tracks(`WHERE playlist_id=?`, again.ID)
	if err != nil || len(tracks) != 1 || tracks[0].Status != statusDone || !e.hasFile(tracks[0]) || audioFiles(e) != 2 {
		t.Fatalf("%+v %v, %d files", tracks, err, audioFiles(e))
	}
}
