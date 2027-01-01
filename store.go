package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

// Options are the per playlist settings. They mirror what TubeSync offered for
// audio sources, so an imported library keeps behaving the same way.
type Options struct {
	URL           string `json:"url"`
	Codec         string `json:"codec"` // opus (saved as .ogg) or m4a
	Template      string `json:"template"`
	Interval      int    `json:"interval"` // minutes, 0 is manual only
	Download      bool   `json:"download"`
	FilterText    string `json:"filterText"`
	FilterInvert  bool   `json:"filterInvert"`
	MinSeconds    int    `json:"minSeconds"`
	MaxSeconds    int    `json:"maxSeconds"`
	CapDays       int    `json:"capDays"`
	SponsorBlock  string `json:"sponsorBlock"` // categories to cut, empty is off
	EmbedMetadata bool   `json:"embedMetadata"`
	EmbedCover    bool   `json:"embedCover"`
	SaveCover     bool   `json:"saveCover"`
	WriteNFO      bool   `json:"writeNfo"`
	WriteJSON     bool   `json:"writeJson"`
	FolderArt     bool   `json:"folderArt"`
	// name new files the way TubeSync 0.13 did, set when importing from it
	LegacyNames bool `json:"legacyNames"`
}

func defaultOptions() Options {
	return Options{
		Codec: "opus", Template: defaultTemplate, Interval: 1440, Download: true,
		SponsorBlock: "all", EmbedMetadata: true, EmbedCover: true, SaveCover: true,
		FolderArt: true,
	}
}

type Playlist struct {
	ID        int64   `json:"id"`
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	Folder    string  `json:"folder"`
	Options   Options `json:"options"`
	LastSync  int64   `json:"lastSync"`
	LastError string  `json:"lastError"`
}

// Meta is what is kept about a song besides its file.
type Meta struct {
	Description string   `json:"description,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	UploadDate  string   `json:"uploadDate,omitempty"` // YYYYMMDD
	Thumbnail   string   `json:"thumbnail,omitempty"`
	// asked for by hand: neither filters nor the duplicate check apply
	Wanted bool `json:"keepDuplicate,omitempty"`
	// the video used instead, when the one in the playlist is dead
	Source string `json:"source,omitempty"`
}

type Track struct {
	ID           int64  `json:"id"`
	PlaylistID   int64  `json:"playlistId"`
	VideoID      string `json:"videoId"`
	Title        string `json:"title"`
	Uploader     string `json:"uploader"`
	Duration     int    `json:"duration"`
	Position     int    `json:"position"`
	Status       string `json:"status"`
	Removed      bool   `json:"removed"`
	File         string `json:"file"`
	Size         int64  `json:"size"`
	Error        string `json:"error"`
	Attempts     int    `json:"attempts"`
	RetryAt      int64  `json:"retryAt"`
	DownloadedAt int64  `json:"downloadedAt"`
	Meta         Meta   `json:"-"`
	Source       string `json:"source"` // Meta.Source, for the page
}

const (
	statusPending     = "pending"
	statusDownloading = "downloading"
	statusDone        = "done"
	statusFailed      = "failed"
	statusSkipped     = "skipped"     // by the user
	statusFiltered    = "filtered"    // by the playlist filters
	statusUnavailable = "unavailable" // private or deleted on YouTube
	statusDuplicate   = "duplicate"   // the song is in the library under another video
)

const maxAttempts = 4

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS playlists (
	id INTEGER PRIMARY KEY,
	key TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	folder TEXT NOT NULL,
	options TEXT NOT NULL,
	last_sync INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS tracks (
	id INTEGER PRIMARY KEY,
	playlist_id INTEGER NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
	video_id TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	uploader TEXT NOT NULL DEFAULT '',
	duration INTEGER NOT NULL DEFAULT 0,
	position INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	removed INTEGER NOT NULL DEFAULT 0,
	file TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	retry_at INTEGER NOT NULL DEFAULT 0,
	downloaded_at INTEGER NOT NULL DEFAULT 0,
	meta TEXT NOT NULL DEFAULT '{}',
	UNIQUE (playlist_id, video_id)
);
CREATE INDEX IF NOT EXISTS tracks_status ON tracks (status, retry_at);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

func openStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	// one connection: no "database is locked", but never query inside a row loop
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	// downloads which were interrupted by a restart start over
	_, err = db.Exec(`UPDATE tracks SET status=? WHERE status=?`, statusPending, statusDownloading)
	return &Store{db}, err
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Setting(key, fallback string) string {
	value := fallback
	_ = s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	return value
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

const playlistColumns = `id, key, name, folder, options, last_sync, last_error`

func scanPlaylist(row interface{ Scan(...any) error }) (Playlist, error) {
	var p Playlist
	var options string
	err := row.Scan(&p.ID, &p.Key, &p.Name, &p.Folder, &options, &p.LastSync, &p.LastError)
	if err == nil {
		err = json.Unmarshal([]byte(options), &p.Options)
	}
	return p, err
}

func (s *Store) Playlist(id int64) (Playlist, error) {
	return scanPlaylist(s.db.QueryRow(`SELECT `+playlistColumns+` FROM playlists WHERE id=?`, id))
}

func (s *Store) Playlists() ([]Playlist, error) {
	rows, err := s.db.Query(`SELECT ` + playlistColumns + ` FROM playlists ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Playlist{}
	for rows.Next() {
		p, err := scanPlaylist(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

var errExists = errors.New("playlist này đã có")

func (s *Store) AddPlaylist(p *Playlist) error {
	options, _ := json.Marshal(p.Options)
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE key=?`, p.Key).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errExists
	}
	res, err := s.db.Exec(`INSERT INTO playlists (key, name, folder, options) VALUES (?,?,?,?)`,
		p.Key, p.Name, p.Folder, string(options))
	if err != nil {
		return err
	}
	p.ID, err = res.LastInsertId()
	return err
}

func (s *Store) SavePlaylist(p Playlist) error {
	options, _ := json.Marshal(p.Options)
	_, err := s.db.Exec(`UPDATE playlists SET name=?, folder=?, options=?, last_sync=?, last_error=? WHERE id=?`,
		p.Name, p.Folder, string(options), p.LastSync, p.LastError, p.ID)
	return err
}

func (s *Store) DeletePlaylist(id int64) error {
	_, err := s.db.Exec(`DELETE FROM playlists WHERE id=?`, id)
	return err
}

func (s *Store) FolderUsed(folder string) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE folder=?`, folder).Scan(&n)
	return n > 0
}

const trackColumns = `id, playlist_id, video_id, title, uploader, duration, position, status, removed, file, size, error, attempts, retry_at, downloaded_at, meta`

func scanTrack(row interface{ Scan(...any) error }) (Track, error) {
	var t Track
	var meta string
	err := row.Scan(&t.ID, &t.PlaylistID, &t.VideoID, &t.Title, &t.Uploader, &t.Duration, &t.Position,
		&t.Status, &t.Removed, &t.File, &t.Size, &t.Error, &t.Attempts, &t.RetryAt, &t.DownloadedAt, &meta)
	if err == nil {
		_ = json.Unmarshal([]byte(meta), &t.Meta)
		t.Source = t.Meta.Source
	}
	return t, err
}

func (s *Store) DeleteTrack(id int64) error {
	_, err := s.db.Exec(`DELETE FROM tracks WHERE id=?`, id)
	return err
}

func (s *Store) Track(id int64) (Track, error) {
	return scanTrack(s.db.QueryRow(`SELECT `+trackColumns+` FROM tracks WHERE id=?`, id))
}

// Tracks selects with a WHERE (and ORDER BY) clause written by the caller.
func (s *Store) Tracks(clause string, args ...any) ([]Track, error) {
	rows, err := s.db.Query(`SELECT `+trackColumns+` FROM tracks `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Track{}
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// SaveTrack inserts, or replaces what is known about a song in a playlist.
func (s *Store) SaveTrack(t *Track) error {
	meta, _ := json.Marshal(t.Meta)
	return s.db.QueryRow(`INSERT INTO tracks (playlist_id, video_id, title, uploader, duration, position, status, removed, file, size, error, attempts, retry_at, downloaded_at, meta)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(playlist_id, video_id) DO UPDATE SET title=excluded.title, uploader=excluded.uploader,
		duration=excluded.duration, position=excluded.position, status=excluded.status, removed=excluded.removed,
		file=excluded.file, size=excluded.size, error=excluded.error, attempts=excluded.attempts,
		retry_at=excluded.retry_at, downloaded_at=excluded.downloaded_at, meta=excluded.meta
		RETURNING id`,
		t.PlaylistID, t.VideoID, t.Title, t.Uploader, t.Duration, t.Position, t.Status, t.Removed,
		t.File, t.Size, t.Error, t.Attempts, t.RetryAt, t.DownloadedAt, string(meta)).Scan(&t.ID)
}

// asideGroups are the songs which will not be downloaded unless asked for.
var asideGroups = map[string]string{
	"skipped":     `status='skipped' AND removed=0`,
	"duplicate":   `status='duplicate' AND removed=0`,
	"filtered":    `status='filtered' AND removed=0`,
	"unavailable": `status='unavailable' AND removed=0`,
	"missing":     `status='done' AND error<>'' AND removed=0`, // the file is gone
	"removed":     `status='done' AND file<>'' AND removed=1`,  // taken out of the playlist
}

func (s *Store) AsideCounts() (map[string]int, error) {
	counts := map[string]int{}
	for name, clause := range asideGroups {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE ` + clause).Scan(&n); err != nil {
			return nil, err
		}
		counts[name] = n
	}
	return counts, nil
}

// Claim takes the next song to download, if there is one.
func (s *Store) Claim() (Track, bool) {
	row := s.db.QueryRow(`UPDATE tracks SET status=? WHERE id=(
		SELECT t.id FROM tracks t JOIN playlists p ON p.id=t.playlist_id
		WHERE t.status=? AND t.retry_at<=?
		AND ((t.removed=0 AND json_extract(p.options,'$.download')=1) OR json_extract(t.meta,'$.keepDuplicate')=1)
		AND t.video_id NOT IN (SELECT video_id FROM tracks WHERE status=?)
		ORDER BY t.retry_at, t.playlist_id, t.position LIMIT 1) RETURNING `+trackColumns,
		statusDownloading, statusPending, time.Now().Unix(), statusDownloading)
	t, err := scanTrack(row)
	return t, err == nil
}
