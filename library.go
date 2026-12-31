package main

// Everything about the files on disk: finding songs which are already there,
// their covers, tags, NFO files and folder art.

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var audioExtensions = map[string]bool{".ogg": true, ".opus": true, ".m4a": true, ".mp3": true, ".flac": true, ".aac": true, ".mka": true, ".webm": true}

type audioFile struct {
	path string // relative to the music directory
	size int64
}

type fileIndex []audioFile

func (e *Engine) indexFiles() fileIndex {
	var index fileIndex
	_ = filepath.WalkDir(e.downloads, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != e.downloads && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !audioExtensions[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		relative, err := filepath.Rel(e.downloads, path)
		if err == nil {
			index = append(index, audioFile{relative, info.Size()})
		}
		return nil
	})
	return index
}

// find returns the file of a video, looking in the playlist's own folder first.
// File names from TubeSync and from here contain the video ID.
func (index fileIndex) find(folder, videoID string) (string, int64, bool) {
	var other *audioFile
	for i, f := range index {
		if !strings.Contains(filepath.Base(f.path), videoID) {
			continue
		}
		if strings.HasPrefix(f.path, folder+string(filepath.Separator)) {
			return f.path, f.size, true
		}
		if other == nil {
			other = &index[i]
		}
	}
	if other != nil {
		return other.path, other.size, true
	}
	return "", 0, false
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o644)
}

// sidecars writes the files which sit next to a song.
func (e *Engine) sidecars(p Playlist, t Track, final, tmp string, order int) {
	stem := strings.TrimSuffix(final, filepath.Ext(final))
	source := firstNonEmpty(t.Meta.Source, t.VideoID)
	if p.Options.SaveCover {
		if err := copyFile(filepath.Join(tmp, source+".jpg"), stem+".jpg"); err != nil {
			log.Printf("cover of %s: %v", t.VideoID, err)
		}
	}
	if p.Options.WriteJSON {
		if err := copyFile(filepath.Join(tmp, source+".info.json"), stem+".info.json"); err != nil {
			log.Printf("info.json of %s: %v", t.VideoID, err)
		}
	}
	if p.Options.WriteNFO {
		if err := os.WriteFile(stem+".nfo", nfo(p, t, filepath.Base(stem)+".jpg", order), 0o644); err != nil {
			log.Printf("nfo of %s: %v", t.VideoID, err)
		}
	}
}

type nfoID struct {
	Type    string `xml:"type,attr"`
	Default string `xml:"default,attr"`
	Value   string `xml:",chardata"`
}

// nfo has the fields TubeSync wrote, apart from ratings.
func nfo(p Playlist, t Track, thumb string, order int) []byte {
	doc := struct {
		XMLName   xml.Name `xml:"episodedetails"`
		Title     string   `xml:"title"`
		ShowTitle string   `xml:"showtitle"`
		Season    string   `xml:"season"`
		Episode   int      `xml:"episode"`
		Plot      string   `xml:"plot"`
		Thumb     string   `xml:"thumb"`
		Runtime   int      `xml:"runtime,omitempty"`
		ID        string   `xml:"id"`
		UniqueID  nfoID    `xml:"uniqueid"`
		Studio    string   `xml:"studio"`
		Aired     string   `xml:"aired"`
		DateAdded string   `xml:"dateadded"`
		Genres    []string `xml:"genre"`
	}{
		Title: t.Title, ShowTitle: p.Name, Season: "1", Episode: order, Plot: t.Meta.Description,
		Runtime: (t.Duration + 30) / 60, ID: t.VideoID,
		UniqueID: nfoID{"youtube", "True", t.VideoID}, Studio: t.Uploader,
		Aired: uploadTime(t.Meta).Format("2006-01-02"), DateAdded: time.Now().Format("2006-01-02 15:04:05"),
		Genres: t.Meta.Categories,
	}
	if p.Options.SaveCover {
		doc.Thumb = thumb
	}
	out, _ := xml.MarshalIndent(doc, "", "  ")
	return append([]byte(xml.Header), append(out, '\n')...)
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func fetchImage(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/jpeg") {
		return nil, fmt.Errorf("không có ảnh JPEG: %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 20<<20))
}

// coverImage is the largest picture YouTube has for a video.
func (e *Engine) coverImage(ctx context.Context, videoID string) ([]byte, error) {
	var err error
	for _, name := range []string{"maxresdefault", "sddefault", "hqdefault"} {
		var data []byte
		if data, err = fetchImage(ctx, e.thumbHost+"/vi/"+videoID+"/"+name+".jpg"); err == nil {
			return data, nil
		}
	}
	return nil, err
}

// folderArt gives a playlist folder a cover, keeping any which is there.
func (e *Engine) folderArt(ctx context.Context, p Playlist, listing Listing) {
	dir := filepath.Join(e.downloads, p.Folder)
	var missing []string
	for _, name := range []string{"cover.jpg", "poster.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 || os.MkdirAll(dir, 0o755) != nil {
		return
	}
	best, height := "", -1
	for _, t := range listing.Thumbnails {
		if t.Height > height {
			best, height = t.URL, t.Height
		}
	}
	data, err := fetchImage(ctx, best)
	if err != nil {
		for _, entry := range listing.Entries {
			if data, err = e.coverImage(ctx, entry.ID); err == nil {
				break
			}
		}
	}
	if err != nil || data == nil {
		return
	}
	for _, name := range missing {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			log.Print(err)
		}
	}
}

func (e *Engine) tag(ctx context.Context, args ...string) (map[string]bool, error) {
	if len(e.tagger) == 0 {
		return nil, errors.New("chưa cấu hình công cụ ghi tag")
	}
	full := append(append([]string{}, e.tagger[1:]...), args...)
	out, err := exec.CommandContext(ctx, e.tagger[0], full...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, errors.New(cutBytes(strings.TrimSpace(string(exit.Stderr)), 300, true))
		}
		return nil, err
	}
	result := map[string]bool{}
	return result, json.Unmarshal(out, &result)
}

// repairTrack adds what a downloaded song is missing: the embedded cover and
// tags, and the cover file next to it. Nothing present is replaced, and the
// audio is not downloaded again.
func (e *Engine) repairTrack(ctx context.Context, p Playlist, t Track) (bool, error) {
	path := filepath.Join(e.downloads, t.File)
	if _, err := os.Stat(path); err != nil {
		return false, err
	}
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	state, err := e.tag(ctx, "info", path)
	if err != nil {
		return false, err
	}
	needEmbed := p.Options.EmbedCover && !state["cover"]
	needTags := p.Options.EmbedMetadata && !state["tags"]
	_, statErr := os.Stat(stem + ".jpg")
	sidecar, _ := os.ReadFile(stem + ".jpg")
	// TubeSync saved these 430 pixels wide: fetch the full size one instead
	needFile := p.Options.SaveCover && (errors.Is(statErr, fs.ErrNotExist) || isSmall(sidecar))
	if !needEmbed && !needTags && !needFile {
		return false, nil
	}
	cover, coverErr := e.coverImage(ctx, firstNonEmpty(t.Meta.Source, t.VideoID))
	if coverErr != nil {
		cover = sidecar
	}
	changed := false
	image := ""
	if cover != nil {
		f, err := os.CreateTemp("", "cover-*.jpg")
		if err != nil {
			return false, err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(cover)
		f.Close()
		if err != nil {
			return false, err
		}
		if needEmbed {
			image = f.Name()
		}
		if needFile && coverErr == nil {
			if err := os.WriteFile(stem+".jpg", cover, 0o644); err != nil {
				return false, err
			}
			changed = true
		}
	}
	tags := map[string]string{}
	if p.Options.EmbedMetadata {
		tags = map[string]string{
			"title": t.Title, "artist": t.Uploader, "date": t.Meta.UploadDate,
			"comment":     "https://www.youtube.com/watch?v=" + firstNonEmpty(t.Meta.Source, t.VideoID),
			"description": t.Meta.Description, "genre": strings.Join(t.Meta.Categories, ", "),
		}
	}
	encoded, _ := json.Marshal(tags)
	if image != "" || needTags {
		result, err := e.tag(ctx, "fill", path, image, string(encoded))
		if err != nil {
			return changed, err
		}
		changed = changed || result["changed"]
	}
	return changed, nil
}

func isSmall(jpeg []byte) bool {
	width := jpegWidth(jpeg)
	return width > 0 && width <= 430
}

func jpegWidth(data []byte) int {
	for i := 2; i+8 < len(data) && data[i] == 0xFF; {
		marker := data[i+1]
		if marker >= 0xC0 && marker <= 0xC3 {
			return int(data[i+7])<<8 | int(data[i+8])
		}
		i += 2 + (int(data[i+2])<<8 | int(data[i+3]))
	}
	return 0
}

// StartRepair runs repairTrack over the downloaded songs in the background.
func (e *Engine) StartRepair(playlistID int64) error {
	tracks, err := e.store.Tracks(`WHERE status=? AND file<>'' AND (?=0 OR playlist_id=?)`,
		statusDone, playlistID, playlistID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.job.Running {
		return errors.New("đang chạy một tác vụ khác")
	}
	e.job = Job{Name: "Bổ sung cover và metadata", Total: len(tracks), Running: true}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		fixed, failed, lastError := 0, 0, ""
		for _, t := range tracks {
			if e.ctx.Err() != nil {
				break
			}
			p, err := e.store.Playlist(t.PlaylistID)
			changed := false
			if err == nil {
				changed, err = e.repairTrack(e.ctx, p, t)
			}
			if changed {
				fixed++
			}
			if err != nil {
				failed++
				lastError = fmt.Sprintf("%s: %v", t.Title, err)
				log.Printf("repair %s: %v", t.VideoID, err)
			}
			e.mu.Lock()
			e.job.Done++
			e.mu.Unlock()
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.job.Running = false
		e.job.Message = fmt.Sprintf("Đã bổ sung %d bài, lỗi %d bài.", fixed, failed)
		if lastError != "" {
			e.job.Message += " Lỗi gần nhất: " + lastError
		}
	}()
	return nil
}
