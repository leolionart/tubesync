package main

// Takes over a TubeSync installation from its SQLite database, so that nothing
// which was downloaded or skipped there is downloaded again.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ImportSource struct {
	Name     string   `json:"name"`
	Folder   string   `json:"folder"`
	URL      string   `json:"url"`
	Done     int      `json:"done"`    // downloaded and the file is there
	Missing  int      `json:"missing"` // downloaded but the file is not found
	Skipped  int      `json:"skipped"`
	Pending  int      `json:"pending"`
	Ignored  bool     `json:"ignored"`
	Warnings []string `json:"warnings"`
}

type ImportReport struct {
	Sources []ImportSource `json:"sources"`
	Applied bool           `json:"applied"`
}

type record map[string]any

func (r record) str(name string) string {
	switch v := r[name].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return ""
}

func (r record) num(name string) int64 {
	switch v := r[name].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case bool:
		if v {
			return 1
		}
	}
	return 0
}

func (r record) is(name string) bool { return r.num(name) != 0 }

func (r record) time(name string) time.Time {
	if t, ok := r[name].(time.Time); ok {
		return t
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", time.RFC3339Nano} {
		if t, err := time.Parse(layout, r.str(name)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// records reads rows by column name: older TubeSync versions lack some columns.
func records(db *sql.DB, query string, args ...any) ([]record, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var list []record
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		r := record{}
		for i, name := range columns {
			r[name] = values[i]
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// openCopy works on a copy of the database, so the original is never written.
func openCopy(path string) (*sql.DB, func(), error) {
	dir, err := os.MkdirTemp("", "tubesync-*")
	if err != nil {
		return nil, nil, err
	}
	remove := func() { os.RemoveAll(dir) }
	for _, suffix := range []string{"", "-wal", "-journal"} {
		err := copyFile(path+suffix, filepath.Join(dir, "db.sqlite3"+suffix))
		if err != nil && suffix == "" {
			remove()
			return nil, nil, fmt.Errorf("không đọc được database TubeSync: %w", err)
		}
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "db.sqlite3"))
	if err != nil {
		remove()
		return nil, nil, err
	}
	return db, func() { db.Close(); remove() }, nil
}

var sponsorCategories = []string{"sponsor", "intro", "outro", "selfpromo", "preview", "filler", "interaction", "music_offtopic", "hook"}

func parseCategories(value string) string {
	words := strings.FieldsFunc(value, func(r rune) bool { return !(r == '_' || r >= 'a' && r <= 'z') })
	if slices.Contains(words, "all") {
		return "all"
	}
	var found []string
	for _, word := range words {
		if slices.Contains(sponsorCategories, word) && !slices.Contains(found, word) {
			found = append(found, word)
		}
	}
	return strings.Join(found, ",")
}

func importOptions(s record, warnings *[]string) (key string, o Options) {
	o = defaultOptions()
	sourceKey := s.str("key")
	switch s.str("source_type") {
	case "p":
		key, o.URL = sourceKey, "https://www.youtube.com/playlist?list="+sourceKey
	case "i":
		key, o.URL = "channel/"+sourceKey, "https://www.youtube.com/channel/"+sourceKey+"/videos"
	default:
		key, o.URL = "c/"+sourceKey, "https://www.youtube.com/c/"+sourceKey+"/videos"
	}
	if s.str("source_acodec") == "MP4A" {
		o.Codec = "m4a"
	}
	if template := s.str("media_format"); template != "" {
		if _, err := fileName(template, nameFields{Source: "a", Title: "a", VideoID: "a", Uploader: "a", PlaylistTitle: "a", Order: 1}); err != nil {
			*warnings = append(*warnings, "Dùng mẫu tên file mặc định: "+err.Error())
		} else {
			o.Template = template
		}
	}
	o.Interval = int(s.num("index_schedule") / 60)
	o.Download = s.is("download_media")
	o.FilterText, o.FilterInvert = s.str("filter_text"), s.is("filter_text_invert")
	if seconds := int(s.num("filter_seconds")); seconds > 0 {
		if s.is("filter_seconds_min") {
			o.MinSeconds = seconds
		} else {
			o.MaxSeconds = seconds
		}
	}
	o.CapDays = int(s.num("download_cap") / 86400)
	o.SponsorBlock = ""
	if s.is("enable_sponsorblock") {
		o.SponsorBlock = parseCategories(s.str("sponsorblock_categories"))
	}
	o.WriteNFO, o.WriteJSON, o.FolderArt = s.is("write_nfo"), s.is("write_json"), s.is("copy_channel_images")
	// always on: songs should carry their own metadata and cover
	o.EmbedMetadata, o.EmbedCover, o.SaveCover, o.FolderArt = true, true, true, true
	if !s.is("embed_metadata") || !s.is("embed_thumbnail") {
		*warnings = append(*warnings, "Nguồn cũ không nhúng đủ tag/cover. Bài mới sẽ được nhúng, bài cũ dùng nút \"Bổ sung cover\".")
	}
	if s.is("delete_old_media") || s.is("delete_removed_media") {
		*warnings = append(*warnings, "Nguồn cũ có tự xoá file. App này mặc định không tự xoá, bật trong Cài đặt nếu cần.")
	}
	return key, o
}

func importMeta(media record, value string) (Meta, string) {
	var data struct {
		Description string   `json:"description"`
		Categories  []string `json:"categories"`
		UploadDate  string   `json:"upload_date"`
		Thumbnail   string   `json:"thumbnail"`
		Uploader    string   `json:"uploader"`
	}
	if json.Unmarshal([]byte(value), &data) != nil || data.Uploader == "" {
		_ = json.Unmarshal([]byte(media.str("metadata")), &data)
	}
	if data.UploadDate == "" {
		if published := media.time("published"); !published.IsZero() {
			data.UploadDate = published.Format("20060102")
		}
	}
	return Meta{Description: data.Description, Categories: data.Categories, UploadDate: data.UploadDate, Thumbnail: data.Thumbnail}, data.Uploader
}

// Import reads a TubeSync database. Without apply it only reports what it would do.
func (e *Engine) Import(path string, apply bool) (ImportReport, error) {
	report := ImportReport{Applied: apply, Sources: []ImportSource{}}
	if !e.importing.TryLock() {
		return report, errors.New("đang đọc dữ liệu TubeSync, chờ một chút")
	}
	defer e.importing.Unlock()
	db, closeDB, err := openCopy(path)
	if err != nil {
		return report, err
	}
	defer closeDB()
	sources, err := records(db, `SELECT * FROM sync_source ORDER BY name`)
	if err != nil {
		return report, fmt.Errorf("đây không phải database TubeSync: %w", err)
	}
	index := e.indexFiles()
	if apply {
		// nothing downloads until the user has looked at the result
		if err := e.store.SetSetting("paused", "1"); err != nil {
			return report, err
		}
	}
	// TubeSync 0.13 keeps metadata in a column, later versions in a table of its own
	tables, err := records(db, `SELECT name FROM sqlite_master WHERE name='sync_media_metadata'`)
	if err != nil {
		return report, err
	}
	for _, s := range sources {
		if strings.HasSuffix(s.str("key"), "/deleted") {
			continue
		}
		item := ImportSource{Name: s.str("name"), Warnings: []string{}}
		if s.str("source_resolution") != "audio" {
			item.Ignored = true
			item.Warnings = append(item.Warnings, "Bỏ qua: nguồn video, app này chỉ tải audio.")
			report.Sources = append(report.Sources, item)
			continue
		}
		key, options := importOptions(s, &item.Warnings)
		options.LegacyNames = len(tables) == 0
		media, err := records(db, `SELECT * FROM sync_media WHERE source_id=?`, s.str("uuid"))
		if err != nil {
			return report, err
		}
		metadata := map[string]string{}
		if rows, err := records(db, `SELECT media_id, value FROM sync_media_metadata WHERE media_id IN (SELECT uuid FROM sync_media WHERE source_id=?)`, s.str("uuid")); err == nil {
			for _, row := range rows {
				metadata[row.str("media_id")] = row.str("value")
			}
		}
		directory := s.str("directory")
		folder := filepath.Join("audio", directory)
		for _, m := range media {
			if file := m.str("media_file"); file != "" && strings.HasPrefix(file, directory+"/") {
				folder = directory // installed with TUBESYNC_DIRECTORY_PREFIX=false
				break
			}
		}
		if !filepath.IsLocal(folder) {
			return report, fmt.Errorf("thư mục nguồn không hợp lệ: %q", folder)
		}
		item.URL, item.Folder = options.URL, folder

		p := Playlist{Key: key, Name: item.Name, Folder: folder, Options: options}
		if apply {
			if err := e.upsertPlaylist(&p); err != nil {
				return report, err
			}
		}
		for position, m := range media {
			t := Track{
				PlaylistID: p.ID, VideoID: m.str("key"), Title: m.str("title"), Position: position + 1,
				Duration: int(m.num("duration")), Status: statusPending,
			}
			if !videoIDPattern.MatchString(t.VideoID) {
				continue
			}
			t.Meta, t.Uploader = importMeta(m, metadata[m.str("uuid")])
			file := strings.TrimPrefix(m.str("media_file"), "/downloads/")
			var size int64
			if file != "" && filepath.IsLocal(file) {
				if stat, err := os.Stat(filepath.Join(e.downloads, file)); err == nil {
					size = stat.Size()
				}
			} else {
				file = ""
			}
			if size == 0 {
				if found, foundSize, ok := index.find(folder, t.VideoID); ok {
					file, size = found, foundSize
				}
			}
			switch {
			case size > 0:
				t.Status, t.File, t.Size = statusDone, file, size
				item.Done++
			case m.is("downloaded"):
				t.Status, t.File = statusDone, file
				t.Error = "không thấy file trên ổ"
				item.Missing++
			// TubeSync also marks "skip" on media it has no publish date for yet
			case m.is("manual_skip") || (m.is("skip") && !m.time("published").IsZero()):
				t.Status = statusSkipped
				item.Skipped++
			default:
				item.Pending++
			}
			if t.Status == statusDone {
				if d := m.time("download_date"); !d.IsZero() {
					t.DownloadedAt = d.Unix()
				}
			}
			if apply {
				if err := e.store.SaveTrack(&t); err != nil {
					return report, err
				}
			}
		}
		if item.Missing > 0 {
			item.Warnings = append(item.Warnings, "Có bài đã tải nhưng không thấy file. Kiểm tra lại đường dẫn thư mục nhạc trước khi nhập.")
		}
		report.Sources = append(report.Sources, item)
	}
	if len(report.Sources) == 0 {
		return report, errors.New("database TubeSync không có nguồn nào")
	}
	return report, nil
}

// upsertPlaylist adds the playlist, or takes over one which was added by hand.
func (e *Engine) upsertPlaylist(p *Playlist) error {
	err := e.store.AddPlaylist(p)
	if !errors.Is(err, errExists) {
		return err
	}
	if err := e.store.db.QueryRow(`SELECT id FROM playlists WHERE key=?`, p.Key).Scan(&p.ID); err != nil {
		return err
	}
	return e.store.SavePlaylist(*p)
}
