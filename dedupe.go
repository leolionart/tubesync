package main

// Keeps one copy of a song: the same video in several playlists, and the same
// song uploaded as different videos.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// words which only say what kind of upload it is. "remix", "live", "cover" and
// "karaoke" are not here: those are different recordings.
var uploadWords = regexp.MustCompile(` (official|music video|lyric video|lyrics video|mv|m v|lyrics|lyric|audio|visualizer|video clip|video|full hd|hd|4k) `)

// songKey is the title without punctuation and upload words.
func songKey(title string) string {
	words := strings.FieldsFunc(strings.ToLower(norm.NFKC.String(title)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
	key := " " + strings.Join(words, "  ") + " "
	// words are doubly spaced so that neighbours can each match
	key = strings.ReplaceAll(key, "music  video", "music video")
	key = strings.ReplaceAll(key, "lyric  video", "lyric video")
	key = strings.ReplaceAll(key, "lyrics  video", "lyrics video")
	key = strings.ReplaceAll(key, "video  clip", "video clip")
	key = strings.ReplaceAll(key, "full  hd", "full hd")
	key = strings.ReplaceAll(key, "m  v", "m v")
	key = uploadWords.ReplaceAllString(key, " ")
	return strings.Join(strings.Fields(key), " ")
}

// sameSong is deliberately strict: a wrong match would leave a song out.
func sameSong(a, b Track) bool {
	const tolerance = 5 // seconds
	if a.Duration <= 0 || b.Duration <= 0 || max(a.Duration-b.Duration, b.Duration-a.Duration) > tolerance {
		return false
	}
	key := songKey(a.Title)
	return utf8.RuneCountInString(key) >= 8 && key == songKey(b.Title)
}

func (e *Engine) SkipSimilar() bool { return e.store.Setting("skipSimilar", "1") == "1" }

// downloaded lists the songs which may be the original of a duplicate.
func (e *Engine) downloaded() ([]Track, error) {
	return e.store.Tracks(`WHERE status=? AND file<>''`, statusDone)
}

// reuse points t at the file another playlist has for the same video. File names
// do not always contain the video ID, so the database is asked.
func (e *Engine) reuse(t *Track, library []Track) bool {
	for _, other := range library {
		if other.VideoID != t.VideoID || other.ID == t.ID {
			continue
		}
		if e.useFile(t, other) {
			return true
		}
	}
	return false
}

func (e *Engine) path(t Track) string { return filepath.Join(e.downloads, t.File) }

// useFile makes t share the file of another track, if it is still there.
func (e *Engine) useFile(t *Track, other Track) bool {
	stat, err := os.Stat(e.path(other))
	if err != nil || stat.Size() == 0 {
		return false
	}
	t.Status, t.File, t.Size, t.Error, t.RetryAt = statusDone, other.File, stat.Size(), "", 0
	source := firstNonEmpty(other.Meta.Source, other.VideoID)
	t.Meta = other.Meta
	t.Meta.Source = ""
	if source != t.VideoID {
		t.Meta.Source = source
	}
	return true
}

// markDuplicate sets t aside when the library already has its song.
func (e *Engine) markDuplicate(t *Track, library []Track) bool {
	if t.Meta.Wanted || !e.SkipSimilar() {
		return false
	}
	for _, other := range library {
		if other.VideoID == t.VideoID || !sameSong(*t, other) {
			continue
		}
		if _, err := os.Stat(filepath.Join(e.downloads, other.File)); err != nil {
			continue
		}
		t.Status, t.RetryAt = statusDuplicate, 0
		t.Error = "trùng với “" + other.Title + "”"
		if p, err := e.store.Playlist(other.PlaylistID); err == nil {
			t.Error += " trong " + p.Name
		}
		return true
	}
	return false
}
