package main

// File naming which matches TubeSync, so new songs land next to the old ones
// under the same scheme.

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const defaultTemplate = "{yyyy_mm_dd}_{source}_{title}_{key}_{format}.{ext}"

// slugify is Django's slugify(allow_unicode=True).
func slugify(value string) string {
	return dashed(strings.ToLower(norm.NFKC.String(value)))
}

// asciiSlug is Django's slugify(), which TubeSync 0.13 used: accents are
// dropped, and so is every letter without an ASCII base, "đ" included.
func asciiSlug(value string) string {
	return dashed(strings.ToLower(strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII {
			return -1
		}
		if r >= 0x1c && r <= 0x1f {
			return ' '
		}
		return r
	}, norm.NFKD.String(value))))
}

func dashed(value string) string {
	var b strings.Builder
	dash := false
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_':
			if dash {
				b.WriteByte('-')
				dash = false
			}
			b.WriteRune(r)
		case r == '-' || unicode.IsSpace(r):
			dash = true
		}
	}
	if dash {
		b.WriteByte('-')
	}
	return strings.Trim(b.String(), "-_")
}

func firstRunes(value string, n int) string {
	runes := []rune(value)
	if len(runes) > n {
		return string(runes[:n])
	}
	return value
}

var ampersand = strings.NewReplacer("&", "and", "+", "and")

func titleSlug(title string) string {
	return firstRunes(slugify(ampersand.Replace(firstRunes(title, 200))), 80)
}

func sourceSlug(name string) string {
	return firstRunes(slugify(ampersand.Replace(strings.ReplaceAll(name, "_", "-"))), 80)
}

// cleanName removes what no filesystem, exFAT and NTFS included, accepts.
func cleanName(value string) string {
	var b strings.Builder
	for _, r := range value {
		if strings.ContainsRune(`<>\/:*?"|%`, r) {
			continue
		}
		// only ASCII whitespace, as TubeSync does: an ideographic space stays
		if strings.ContainsRune("\t\n\r\v\f", r) {
			r = ' '
		}
		if r > 30 {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// cutBytes keeps whole runes within n bytes, from the start or from the end.
func cutBytes(value string, n int, fromEnd bool) string {
	if len(value) <= n {
		return value
	}
	if n <= 0 {
		return ""
	}
	if fromEnd {
		value = value[len(value)-n:]
		for len(value) > 0 && !utf8.RuneStart(value[0]) {
			value = value[1:]
		}
		return value
	}
	for n > 0 && !utf8.RuneStart(value[n]) {
		n--
	}
	return value[:n]
}

// truncateName shortens from the middle, keeping the video ID near the end,
// cutting at the same places as TubeSync.
func truncateName(name string) string {
	const limit, marker = 216, "_..._"
	if len(name) <= limit {
		return name
	}
	ext := path.Ext(name)
	stem := cleanName(strings.TrimSuffix(name, ext))
	budget := limit - len(ext) - len(marker)
	tailSize := min(budget/2, limit/3)
	head := strings.TrimRightFunc(cutBytes(stem, budget-tailSize, false), unicode.IsSpace)
	tail := strings.TrimLeftFunc(cutBytes(stem, tailSize, true), unicode.IsSpace)
	return head + marker + tail + ext
}

var placeholder = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

type nameFields struct {
	Source, Title, VideoID, Uploader, Codec, PlaylistTitle string
	Date                                                   time.Time
	Order                                                  int
	Legacy                                                 bool // TubeSync 0.13
}

func extension(codec string) string {
	if codec == "m4a" {
		return "m4a"
	}
	return "ogg"
}

// fileName renders the template to a path relative to the playlist folder.
func fileName(template string, f nameFields) (string, error) {
	acodec := "opus"
	if f.Codec == "m4a" {
		acodec = "mp4a"
	}
	order := ""
	if f.Order > 0 {
		order = fmt.Sprintf("%02d", f.Order)
	}
	values := map[string]string{
		"yyyymmdd": f.Date.Format("20060102"), "yyyy_mm_dd": f.Date.Format("2006-01-02"),
		"yyyy_0mm_dd": f.Date.Format("2006-001-02"), "yyyy": f.Date.Format("2006"),
		"mm": f.Date.Format("01"), "dd": f.Date.Format("02"),
		"source": sourceSlug(f.Source), "source_full": cleanName(f.Source),
		"title": titleSlug(f.Title), "title_full": cleanName(f.Title),
		"key": f.VideoID, "format": "audio-" + acodec, "playlist_title": cleanName(f.PlaylistTitle),
		"video_order": order, "ext": extension(f.Codec), "resolution": "audio", "height": "",
		"width": "", "vcodec": "", "acodec": acodec, "fps": "", "hdr": "",
		"uploader": cleanName(f.Uploader),
	}
	// the month is zero padded to three digits by "yyyy_0mm_dd"
	values["yyyy_0mm_dd"] = fmt.Sprintf("%s-0%s-%s", values["yyyy"], values["mm"], values["dd"])
	if f.Legacy {
		values["source"] = firstRunes(asciiSlug(ampersand.Replace(strings.ReplaceAll(f.Source, "_", "-"))), 80)
		values["title"] = firstRunes(asciiSlug(ampersand.Replace(strings.ReplaceAll(f.Title, "_", "-"))), 80)
		values["format"] = acodec
		values["uploader"] = strings.ReplaceAll(f.Uploader, "/", "")
	}
	var unknown []string
	result := placeholder.ReplaceAllStringFunc(template, func(m string) string {
		value, ok := values[m[1:len(m)-1]]
		if !ok {
			unknown = append(unknown, m)
		}
		return value
	})
	if len(unknown) > 0 {
		return "", fmt.Errorf("mẫu tên file có biến không hỗ trợ: %s", strings.Join(unknown, " "))
	}
	result = strings.TrimLeft(result, "/")
	for _, part := range strings.Split(result, "/") {
		if part == ".." || part == "." || part == "" {
			return "", fmt.Errorf("mẫu tên file tạo ra đường dẫn không hợp lệ: %q", result)
		}
	}
	dir, base := path.Split(result)
	return dir + truncateName(base), nil
}
