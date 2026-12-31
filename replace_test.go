package main

import (
	"errors"
	"testing"
)

func TestGoneForGood(t *testing.T) {
	for message, want := range map[string]bool{
		"ERROR: [youtube] x: Video unavailable. This video is not available":                                                      true,
		"ERROR: [youtube] x: Video unavailable. This video is private":                                                            true,
		"ERROR: [youtube] x: Video unavailable. This content isn't available, try again later. The session has been rate-limited": false,
		"ERROR: [youtube] x: Sign in to confirm you're not a bot":                                                                 false,
		"ERROR: unable to download video data: HTTP Error 403: Forbidden":                                                         false,
	} {
		if goneForGood(errors.New(message)) != want {
			t.Error(message)
		}
	}
}

// Titles and lengths as YouTube returned them for songs of a real library.
func TestStandsIn(t *testing.T) {
	type c struct {
		title, uploader string
		duration        int
		found, channel  string
		length          int
		want            bool
	}
	for _, x := range []c{
		{"The Night We Met", "Lord Huron", 209, "Lord Huron - The Night We Met (Official Audio)", "Lord Huron", 209, true},
		{"The Night We Met", "Lord Huron", 209, "Lord Huron - The Night We Met (Live on KEXP)", "KEXP", 209, false},
		{"Sài Gòn Buồn Quá Em Ơi (feat. JASON Ehh)", "Dế Choắt", 319, "DẾ CHOẮT - Sài Gòn buồn quá em ơi ft. Jason Ehh (Official MV)", "Dế Choắt", 319, true},
		{"Sài Gòn Buồn Quá Em Ơi (feat. JASON Ehh)", "Dế Choắt", 319, "Dế Choắt - Sài Gòn buồn quá em ơi (Official MV)", "Dế Choắt", 430, false},
		{"Khi Mà", "Ronboogz", 229, "KHI MÀ | RONBOOGZ (Official)", "Ronboogz", 229, true},
		{"Lấy Đi", "Sol7 DCOD", 182, "Sol7 - Lấy Đi (Official MV)", "Sol7 DCOD", 218, false},
		{"Lấy Đi", "Sol7 DCOD", 182, "Sol7 x Tân Trần - Lấy Đi (Guitar Version)", "Sol7 DCOD", 180, false},
		{"Sao Em Ra Di rmx (feat. Storm Kid)", "7dnight", 158, "7dnight - Sao Em Ra Đi", "7dnight", 158, false},
		{"Đầu Đường Xó Chợ", "Obito Official", 185, "Obito - Đầu Đường Xó Chợ", "Someone", 186, true},
		{"Khi Mà", "Ronboogz", 229, "Khi Mà", "Another Singer", 229, false},
		{"HONGKONG1 ORIGINAL", "Release - Topic", 265, "HONGKONG1 ORIGINAL", "Someone", 265, false},
	} {
		song := Track{Title: x.title, Uploader: x.uploader, Duration: x.duration}
		if got := standsIn(song, Alternative{Title: x.found, Channel: x.channel, Duration: x.length}); got != x.want {
			t.Errorf("%q -> %q (%ds): %v", x.title, x.found, x.length, got)
		}
	}
}

func TestDeadVideoIsReplaced(t *testing.T) {
	e := testEngine(t)
	p := addPlaylist(t, e, "PL1", `{"id":"deadvideo01","title":"Khi Mà","uploader":"Ronboogz","duration":229}`)
	// the next listing is the answer to the search; its first match is dead too
	listing(t, `{"entries":[
		{"id":"wronglength","title":"Ronboogz - Khi Mà","channel":"Ronboogz","duration":300},
		{"id":"deadvideo02","title":"Ronboogz - Khi Mà","channel":"Ronboogz","duration":229},
		{"id":"goodvideo01","title":"KHI MÀ | RONBOOGZ","channel":"Ronboogz","duration":229}]}`)
	if !e.next() {
		t.Fatal("nothing to do")
	}
	song := byVideo(t, e)["deadvideo01"]
	if song.Status != statusDone || song.Source != "goodvideo01" || song.Title != "Khi Mà" || !e.hasFile(song) {
		t.Fatalf("%+v", song)
	}

	// nothing sure: set aside at once, and not queued again by a scan
	const other = `{"id":"deadvideo03","title":"Lấy Đi","uploader":"Sol7","duration":182}`
	p = addPlaylist(t, e, "PL2", other)
	listing(t, `{"entries":[{"id":"longerone01","title":"Sol7 - Lấy Đi","channel":"Sol7","duration":218}]}`)
	e.next()
	song = byVideo(t, e)["deadvideo03"]
	if song.Status != statusUnavailable || song.Error == "" || song.Source != "" {
		t.Fatalf("%+v", song)
	}
	listing(t, `{"title":"PL2","entries":[`+other+`]}`)
	if err := e.Scan(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if e.next() {
		t.Error("a dead video was queued again")
	}

	// the user may choose anyway
	if err := e.Replace(song.ID, "--exec=x"); err == nil {
		t.Error("accepted a bad video ID")
	}
	if err := e.Replace(song.ID, "longerone01"); err != nil {
		t.Fatal(err)
	}
	e.next()
	if song = byVideo(t, e)["deadvideo03"]; song.Status != statusDone || song.Source != "longerone01" {
		t.Fatalf("%+v", song)
	}
}
