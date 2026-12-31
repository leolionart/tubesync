package main

// Finds another upload of a song whose video cannot be played any more.

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	goneError = regexp.MustCompile(`(?i)video unavailable|private video|video is private|has been removed|account .*terminated`)
	// these also start with "Video unavailable", but pass
	blockedError = regexp.MustCompile(`(?i)try again later|rate-limited|captcha|confirm you.re not a bot`)
)

// goneForGood tells a dead video from an error which trying again may solve.
func goneForGood(err error) bool {
	return goneError.MatchString(err.Error()) && !blockedError.MatchString(err.Error())
}

// Alternative is a search result which may stand in for a song.
type Alternative struct {
	VideoID  string `json:"videoId"`
	Title    string `json:"title"`
	Channel  string `json:"channel"`
	Duration int    `json:"duration"`
	Match    bool   `json:"match"` // sure enough to be used without asking
}

// plain is lower case words without accents or punctuation, padded with spaces.
func plain(value string) string {
	value = strings.NewReplacer("đ", "d", "Đ", "d").Replace(value)
	words := strings.FieldsFunc(strings.ToLower(norm.NFKD.String(value)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
	joined := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, strings.Join(words, " "))
	return " " + joined + " "
}

var (
	brackets    = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	featuring   = regexp.MustCompile(`(?i)\s(ft|feat|featuring|prod)\b.*$`)
	channelWord = regexp.MustCompile(`(?i)\b(official|channel|topic|vevo|music|release|records|entertainment)\b`)
	// each names another recording of a song
	variants = []string{"remix", "rmx", "mix", "live", "cover", "karaoke", "beat", "instrumental", "acoustic", "guitar", "piano",
		"sped", "speed", "slowed", "reverb", "nightcore", "lofi", "lo fi", "version", "ver", "mashup", "medley", "8d", "loop",
		"reaction", "tiktok", "jazzhop", "house", "demo", "teaser", "trailer", "playlist", "album"}
)

func coreTitle(title string) string {
	return strings.TrimSpace(featuring.ReplaceAllString(brackets.ReplaceAllString(title, " "), ""))
}

func artistName(uploader string) string {
	return strings.Trim(channelWord.ReplaceAllString(uploader, ""), " -|")
}

// standsIn is strict: same title and artist, about the same length, and the
// same kind of recording. Anything less is left for the user to choose.
func standsIn(t Track, a Alternative) bool {
	const tolerance = 5 // seconds
	if t.Duration <= 0 || a.Duration <= 0 || max(t.Duration-a.Duration, a.Duration-t.Duration) > tolerance {
		return false
	}
	title, artist := plain(coreTitle(t.Title)), plain(artistName(t.Uploader))
	found, channel := plain(a.Title), plain(a.Channel)
	if strings.TrimSpace(title) == "" || strings.TrimSpace(artist) == "" || !strings.Contains(found, title) {
		return false
	}
	if !strings.Contains(found, artist) && !strings.Contains(channel, artist) {
		return false
	}
	original := plain(t.Title)
	for _, word := range variants {
		if strings.Contains(original, " "+word+" ") != strings.Contains(found, " "+word+" ") {
			return false
		}
	}
	return true
}

func searchQuery(t Track) string {
	return strings.Join(strings.Fields(artistName(t.Uploader)+" "+coreTitle(t.Title)), " ")
}

// Alternatives searches YouTube, sure matches first.
func (e *Engine) Alternatives(ctx context.Context, t Track, query string) ([]Alternative, error) {
	query = firstNonEmpty(strings.TrimSpace(query), searchQuery(t))
	if query == "" {
		return nil, errors.New("không rõ tên bài, hãy gõ tên để tìm")
	}
	listing, err := e.yt.List(ctx, "ytsearch10:"+firstRunes(query, 200))
	if err != nil {
		return nil, err
	}
	list := []Alternative{}
	for _, entry := range listing.Entries {
		if !videoIDPattern.MatchString(entry.ID) || entry.ID == t.VideoID || entry.Duration <= 0 {
			continue
		}
		a := Alternative{VideoID: entry.ID, Title: entry.Title, Channel: firstNonEmpty(entry.Channel, entry.Uploader), Duration: int(entry.Duration)}
		a.Match = standsIn(t, a)
		list = append(list, a)
	}
	slices.SortStableFunc(list, func(a, b Alternative) int {
		switch {
		case a.Match == b.Match:
			return 0
		case a.Match:
			return -1
		}
		return 1
	})
	return list, nil
}

// replaceGone is called when the video of t turned out to be dead. It downloads
// a sure match, or else sets the song aside with the reason.
func (e *Engine) replaceGone(ctx context.Context, p Playlist, t *Track, library []Track, cause error, report func(func(*Progress))) error {
	dead := []string{t.VideoID, t.Meta.Source}
	reason := "video gốc không còn xem được"
	if strings.Contains(strings.ToLower(cause.Error()), "private") {
		reason = "video gốc đã chuyển thành riêng tư"
	}
	if t.Title == "" {
		reason += ", không rõ tên bài"
	} else {
		report(func(p *Progress) { *p = Progress{Stage: "searching"} })
		found, err := e.Alternatives(ctx, *t, "")
		if err != nil {
			return err
		}
		tried := 0
		for _, a := range found {
			if !a.Match || slices.Contains(dead, a.VideoID) || tried == 3 {
				continue
			}
			tried++
			t.Meta.Source = a.VideoID
			for _, other := range library {
				if other.ID != t.ID && (other.VideoID == a.VideoID || other.Meta.Source == a.VideoID) && e.useFile(t, other) {
					return nil
				}
			}
			err := e.download(ctx, p, t, report)
			if err == nil {
				log.Printf("%s (%s) replaced by %s", t.Title, t.VideoID, a.VideoID)
				return nil
			}
			if ctx.Err() != nil || !goneForGood(err) {
				return err
			}
		}
		reason += ", chưa tìm được bản đủ giống"
	}
	t.Meta.Source = ""
	t.Status, t.Error, t.RetryAt = statusUnavailable, reason, 0
	return nil
}

// Replace downloads a song from a video the user chose.
func (e *Engine) Replace(id int64, videoID string) error {
	if !videoIDPattern.MatchString(videoID) {
		return errors.New("mã video không hợp lệ")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Track(id)
	if err != nil {
		return err
	}
	if t.Status == statusDownloading {
		return errors.New("bài này đang tải")
	}
	if t.Status == statusDone && e.hasFile(t) {
		return errors.New("file vẫn còn trên ổ, hãy xoá file trước nếu muốn đổi bản khác")
	}
	t.Status, t.Error, t.Attempts, t.RetryAt, t.File = statusPending, "", 0, 0, ""
	t.Meta.Source, t.Meta.Wanted = videoID, true
	defer e.Wake()
	return e.store.SaveTrack(&t)
}

func (e *Engine) hasFile(t Track) bool {
	stat, err := os.Stat(e.path(t))
	return t.File != "" && err == nil && stat.Size() > 0
}
