package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Active struct {
	track      Track
	TrackID    int64    `json:"trackId"`
	PlaylistID int64    `json:"playlistId"`
	VideoID    string   `json:"videoId"`
	Title      string   `json:"title"`
	Playlist   string   `json:"playlist"`
	Progress   Progress `json:"progress"`
	cancel     context.CancelFunc
}

// Job is a long running task other than downloading.
type Job struct {
	Name    string `json:"name"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Message string `json:"message"`
	Running bool   `json:"running"`
}

type Engine struct {
	store     *Store
	yt        *YtDlp
	downloads string // the music directory
	delay     time.Duration
	tagger    []string // command which reads and fills file tags
	thumbHost string

	importing sync.Mutex

	mu       sync.Mutex
	active   map[int64]*Active
	scans    []int64 // waiting to be listed
	scanning int64
	notices  map[int64]string // what the last scan of a playlist has to say
	job      Job

	wake     chan struct{}
	scanWake chan struct{}
	ctx      context.Context
	wg       sync.WaitGroup
}

func newEngine(store *Store, yt *YtDlp, downloads string) *Engine {
	return &Engine{
		store: store, yt: yt, downloads: downloads,
		thumbHost: "https://i.ytimg.com",
		active:    map[int64]*Active{},
		notices:   map[int64]string{},
		wake:      make(chan struct{}, 3),
		scanWake:  make(chan struct{}, 1),
		ctx:       context.Background(),
	}
}

const maxWorkers = 3

func (e *Engine) Start(ctx context.Context) {
	e.ctx = ctx
	e.wg.Add(maxWorkers + 2)
	for i := range maxWorkers {
		go e.downloader(i)
	}
	go e.scanner()
	go e.scheduler()
}

func (e *Engine) Wait() { e.wg.Wait() }

func (e *Engine) Paused() bool { return e.store.Setting("paused", "0") == "1" }

func (e *Engine) Concurrency() int {
	n, _ := strconv.Atoi(e.store.Setting("concurrency", "1"))
	return max(1, min(maxWorkers, n))
}

// Wake tells the downloaders there may be work.
func (e *Engine) Wake() {
	for range maxWorkers {
		select {
		case e.wake <- struct{}{}:
		default:
		}
	}
}

func (e *Engine) scheduler() {
	defer e.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		playlists, err := e.store.Playlists()
		if err != nil {
			log.Print("scheduler: ", err)
		}
		e.emptyTrash(time.Now())
		now := time.Now().Unix()
		for _, p := range playlists {
			if p.Options.Interval > 0 && now-p.LastSync >= int64(p.Options.Interval)*60 {
				e.RequestScan(p.ID)
			}
		}
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RequestScan queues a playlist to be listed, once.
func (e *Engine) RequestScan(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.scanning == id || slices.Contains(e.scans, id) {
		return false
	}
	e.scans = append(e.scans, id)
	select {
	case e.scanWake <- struct{}{}:
	default:
	}
	return true
}

func (e *Engine) scanner() {
	defer e.wg.Done()
	for {
		e.mu.Lock()
		e.scanning = 0
		if len(e.scans) > 0 {
			e.scanning, e.scans = e.scans[0], e.scans[1:]
		}
		id := e.scanning
		e.mu.Unlock()
		if id == 0 {
			select {
			case <-e.ctx.Done():
				return
			case <-e.scanWake:
				continue
			}
		}
		if err := e.Scan(e.ctx, id); err != nil {
			log.Printf("scan of playlist %d: %v", id, err)
		}
		if e.ctx.Err() != nil {
			return
		}
	}
}

var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{5,20}$`)

func filtered(o Options, title string, duration int) bool {
	if o.FilterText != "" {
		re, err := regexp.Compile(o.FilterText)
		if err == nil && re.MatchString(title) == o.FilterInvert {
			return true
		}
	}
	if duration > 0 {
		if o.MinSeconds > 0 && duration < o.MinSeconds {
			return true
		}
		if o.MaxSeconds > 0 && duration > o.MaxSeconds {
			return true
		}
	}
	return false
}

// Scan lists a playlist and records what is in it. Songs already on disk are
// marked as downloaded instead of being queued.
func (e *Engine) Scan(ctx context.Context, id int64) error {
	p, err := e.store.Playlist(id)
	if err != nil {
		return err
	}
	listing, err := e.yt.List(ctx, p.Options.URL)
	if err == nil {
		err = e.apply(&p, listing)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p.LastSync = time.Now().Unix()
	p.LastError = ""
	if err != nil {
		p.LastError = err.Error()
	}
	if saveErr := e.store.SavePlaylist(p); saveErr != nil {
		return saveErr
	}
	if err == nil {
		notice, pruneErr := e.prune(ctx, p, listing)
		if pruneErr != nil {
			log.Printf("deleting removed songs of %s: %v", p.Name, pruneErr)
			notice = "Chưa xoá được bài đã bỏ: " + pruneErr.Error()
		}
		e.mu.Lock()
		e.notices[p.ID] = notice
		e.mu.Unlock()
	}
	e.Wake()
	if err == nil && p.Options.FolderArt {
		e.folderArt(ctx, p, listing)
	}
	return err
}

func (e *Engine) apply(p *Playlist, listing Listing) error {
	existing, err := e.store.Tracks(`WHERE playlist_id=?`, p.ID)
	if err != nil {
		return err
	}
	known := map[string]Track{}
	listed := 0
	for _, t := range existing {
		known[t.VideoID] = t
		if !t.Removed {
			listed++
		}
	}
	if len(listing.Entries) == 0 && listed > 0 {
		return errors.New("YouTube trả về playlist rỗng, giữ nguyên danh sách cũ")
	}
	if p.Name == p.Key && listing.Title != "" {
		p.Name = listing.Title
	}
	if p.Folder == "" {
		p.Folder = e.newFolder(p.Name, p.Key)
	}
	index := e.indexFiles()
	library, err := e.downloaded()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for position, entry := range listing.Entries {
		if !videoIDPattern.MatchString(entry.ID) || seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		t, old := known[entry.ID]
		if !old {
			t = Track{PlaylistID: p.ID, VideoID: entry.ID, Status: statusPending}
		}
		gone := entry.Title == "[Private video]" || entry.Title == "[Deleted video]"
		if !gone {
			if entry.Title != "" {
				t.Title = entry.Title
			}
			if u := firstNonEmpty(entry.Uploader, entry.Channel); u != "" {
				t.Uploader = u
			}
			if entry.Duration > 0 {
				t.Duration = int(entry.Duration)
			}
		}
		t.Position, t.Removed = position+1, false
		if t.Status == statusPending || t.Status == statusFiltered || t.Status == statusUnavailable || t.Status == statusFailed || t.Status == statusDuplicate {
			if t.Status == statusDuplicate {
				t.Error = "" // decided again below
			}
			if file, size, found := index.find(p.Folder, entry.ID); found {
				t.Status, t.File, t.Size, t.Error = statusDone, file, size, ""
			} else if e.reuse(&t, library) {
				// another playlist has it
			} else if gone {
				t.Status = statusUnavailable
			} else if t.Status != statusFailed && !(t.Status == statusUnavailable && t.Error != "") {
				// a video found dead when downloading is not tried on every scan
				t.Status = statusPending
				if !t.Meta.Wanted && filtered(p.Options, t.Title, t.Duration) {
					t.Status = statusFiltered
				} else {
					e.markDuplicate(&t, library)
				}
			}
		}
		if err := e.store.SaveTrack(&t); err != nil {
			return err
		}
	}
	for videoID, t := range known {
		if !seen[videoID] && !t.Removed && listing.complete() {
			t.Removed = true
			if err := e.store.SaveTrack(&t); err != nil {
				return err
			}
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (e *Engine) newFolder(name, key string) string {
	base := strings.Trim(cutBytes(strings.ReplaceAll(cleanName(name), "$", ""), 100, false), ". ")
	if base == "" {
		base = key
	}
	folder := filepath.Join("audio", base)
	for n := 2; e.store.FolderUsed(folder); n++ {
		folder = filepath.Join("audio", fmt.Sprintf("%s (%d)", base, n))
	}
	return folder
}

func (e *Engine) downloader(n int) {
	defer e.wg.Done()
	for {
		worked, downloaded := false, false
		if n < e.Concurrency() && !e.Paused() && e.ctx.Err() == nil {
			worked, downloaded = e.step()
		}
		if worked && !downloaded {
			continue // nothing was asked of YouTube, no need to wait
		}
		if worked {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(e.delay):
			}
			continue
		}
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
		case <-time.After(5 * time.Second):
		}
	}
}

// next handles one waiting song and reports whether there was one.
func (e *Engine) next() bool {
	worked, _ := e.step()
	return worked
}

// step also reports whether YouTube was asked for anything.
func (e *Engine) step() (worked, downloaded bool) {
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()

	// claimed and registered together, so that skipping cannot slip between
	e.mu.Lock()
	t, ok := e.store.Claim()
	if !ok {
		e.mu.Unlock()
		return false, false
	}
	p, err := e.store.Playlist(t.PlaylistID)
	if err != nil {
		e.mu.Unlock()
		log.Print(err)
		return false, false
	}
	// another upload of the song is on its way: look again when it is done
	if !t.Meta.Wanted && e.SkipSimilar() {
		for _, running := range e.active {
			if sameSong(t, running.track) {
				t.Status, t.RetryAt = statusPending, time.Now().Add(time.Minute).Unix()
				err := e.store.SaveTrack(&t)
				e.mu.Unlock()
				if err != nil {
					log.Print(err)
				}
				return false, false
			}
		}
	}
	a := &Active{
		track:   t,
		TrackID: t.ID, PlaylistID: p.ID, VideoID: t.VideoID, Title: firstNonEmpty(t.Title, t.VideoID),
		Playlist: p.Name, Progress: Progress{Stage: "preparing"}, cancel: cancel,
	}
	e.active[t.ID] = a
	e.mu.Unlock()

	downloaded, err = e.fetch(ctx, p, &t, func(change func(*Progress)) {
		e.mu.Lock()
		defer e.mu.Unlock()
		change(&a.Progress)
	})

	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.active, t.ID)
	current, getErr := e.store.Track(t.ID)
	if getErr != nil || current.Status != statusDownloading {
		return true, downloaded // skipped or deleted meanwhile
	}
	switch {
	case e.ctx.Err() != nil:
		t.Status = statusPending
	case err != nil:
		t.Attempts++
		t.Error = err.Error()
		t.Status = statusFailed
		if t.Attempts < maxAttempts {
			t.Status = statusPending
			backoff := []time.Duration{10 * time.Minute, time.Hour, 6 * time.Hour}
			t.RetryAt = time.Now().Add(backoff[t.Attempts-1]).Unix()
		}
		log.Printf("download %s: %v", t.VideoID, err)
	}
	if err := e.store.SaveTrack(&t); err != nil {
		log.Print(err)
	}
	return true, downloaded
}

// fetch downloads into a temporary directory, then files the song the way
// TubeSync did. On success t describes the result. Nothing is downloaded when
// the song is there already.
func (e *Engine) fetch(ctx context.Context, p Playlist, t *Track, report func(func(*Progress))) (bool, error) {
	if file, size, found := e.indexFiles().find(p.Folder, t.VideoID); found {
		t.Status, t.File, t.Size, t.Error = statusDone, file, size, ""
		return false, nil
	}
	library, err := e.downloaded()
	if err != nil {
		return false, err
	}
	if e.reuse(t, library) || e.markDuplicate(t, library) {
		return false, nil
	}
	err = e.download(ctx, p, t, report)
	if err != nil && ctx.Err() == nil && goneForGood(err) {
		err = e.replaceGone(ctx, p, t, library, err, report)
	}
	return true, err
}

func (e *Engine) download(ctx context.Context, p Playlist, t *Track, report func(func(*Progress))) error {
	source := firstNonEmpty(t.Meta.Source, t.VideoID)
	tmp := filepath.Join(e.downloads, ".tmp", strconv.FormatInt(t.ID, 10))
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	options := p.Options
	if t.Meta.Wanted {
		options.CapDays = 0
	}
	err := e.yt.Download(ctx, DownloadRequest{
		URL: "https://www.youtube.com/watch?v=" + source, Dir: tmp, Options: options,
	}, report)
	if ctx.Err() != nil {
		os.RemoveAll(tmp)
	}
	if err != nil {
		return err
	}
	info, err := readInfo(tmp, source)
	if err != nil {
		return fmt.Errorf("yt-dlp không tạo info.json: %w", err)
	}
	audio := ""
	for _, ext := range []string{"opus", "ogg", "m4a"} {
		candidate := filepath.Join(tmp, source+"."+ext)
		if _, err := os.Stat(candidate); err == nil {
			audio = candidate
			break
		}
	}
	if audio == "" {
		if options.CapDays > 0 {
			os.RemoveAll(tmp)
			t.Status, t.Error = statusFiltered, "cũ hơn giới hạn ngày của playlist"
			return nil
		}
		return errors.New("yt-dlp không tạo ra file âm thanh")
	}

	if t.Meta.Source == "" || t.Title == "" { // a stand-in keeps the name of the song it replaces
		t.Title, t.Uploader = firstNonEmpty(info.Title, t.Title), firstNonEmpty(info.Uploader, t.Uploader)
	}
	if info.Duration > 0 {
		t.Duration = int(info.Duration)
	}
	t.Meta = Meta{Description: info.Description, Categories: info.Categories, UploadDate: info.UploadDate, Thumbnail: info.Thumbnail, Wanted: t.Meta.Wanted, Source: t.Meta.Source}
	order := e.episode(p, *t)
	name, err := fileName(p.Options.Template, nameFields{
		Source: p.Name, Title: t.Title, VideoID: t.VideoID, Uploader: t.Uploader,
		Codec: p.Options.Codec, PlaylistTitle: info.PlaylistTitle, Date: uploadTime(t.Meta), Order: order,
		Legacy: p.Options.LegacyNames,
	})
	if err != nil {
		return err
	}
	relative := e.freeName(filepath.Join(p.Folder, name), t.VideoID)
	final := filepath.Join(e.downloads, relative)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}
	// never write over a file which is already there
	if _, err := os.Stat(final); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(audio, final); err != nil {
			return err
		}
	}
	stat, err := os.Stat(final)
	if err != nil {
		return err
	}
	e.sidecars(p, *t, final, tmp, order)
	os.RemoveAll(tmp)
	t.Status, t.File, t.Size, t.Error = statusDone, relative, stat.Size(), ""
	t.DownloadedAt, t.RetryAt, t.Attempts = time.Now().Unix(), 0, 0
	return nil
}

// freeName adds the video ID when the name is taken by another song, which
// happens with templates that have no {key}.
func (e *Engine) freeName(relative, videoID string) string {
	dir, base := filepath.Split(relative)
	if strings.Contains(base, videoID) {
		return relative
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" { // a title without any letter the naming keeps
		return dir + videoID + ext
	}
	if _, err := os.Stat(filepath.Join(e.downloads, relative)); errors.Is(err, fs.ErrNotExist) {
		return relative
	}
	return dir + stem + "_" + videoID + ext
}

func uploadTime(m Meta) time.Time {
	if d, err := time.Parse("20060102", m.UploadDate); err == nil {
		return d
	}
	return time.Now()
}

// episode numbers songs by upload date, as TubeSync did for playlists.
func (e *Engine) episode(p Playlist, t Track) int {
	tracks, err := e.store.Tracks(`WHERE playlist_id=? AND id<>?`, p.ID, t.ID)
	if err != nil {
		return 0
	}
	n := 1
	for _, other := range tracks {
		if other.Meta.UploadDate != "" && other.Meta.UploadDate <= t.Meta.UploadDate {
			n++
		}
	}
	return n
}

// Skip stops a song from being downloaded, cancelling it if it is running.
func (e *Engine) Skip(id int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Track(id)
	if err != nil {
		return err
	}
	if t.Status == statusDone {
		return errors.New("bài này đã tải rồi")
	}
	// t.Error stays: it tells why the song was skipped
	t.Status, t.RetryAt = statusSkipped, 0
	if a := e.active[id]; a != nil {
		a.cancel()
	}
	return e.store.SaveTrack(&t)
}

// Retry queues a song again. For a downloaded song this downloads it anew, and
// only when its file is gone.
func (e *Engine) Retry(id int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Track(id)
	if err != nil {
		return err
	}
	if t.Status == statusDownloading {
		return nil
	}
	if t.Status == statusDone {
		if _, err := os.Stat(filepath.Join(e.downloads, t.File)); err == nil {
			return errors.New("file vẫn còn trên ổ, hãy xoá file trước nếu muốn tải lại")
		}
	}
	if t.Removed || t.Status == statusDuplicate || t.Status == statusFiltered || t.Status == statusSkipped {
		t.Meta.Wanted = true
	}
	t.Status, t.Error, t.Attempts, t.RetryAt, t.File = statusPending, "", 0, 0, ""
	defer e.Wake()
	return e.store.SaveTrack(&t)
}

// RetryFailed queues every failed song, of one playlist or of all when 0.
func (e *Engine) RetryFailed(playlistID int64) (int, error) {
	tracks, err := e.store.Tracks(`WHERE (status=? OR (status=? AND error<>'')) AND (?=0 OR playlist_id=?)`,
		statusFailed, statusPending, playlistID, playlistID)
	if err != nil {
		return 0, err
	}
	for _, t := range tracks {
		t.Status, t.Attempts, t.RetryAt, t.Error = statusPending, 0, 0, ""
		if err := e.store.SaveTrack(&t); err != nil {
			return 0, err
		}
	}
	e.Wake()
	return len(tracks), nil
}

func (e *Engine) DeletePlaylist(id int64, removeFiles bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, a := range e.active {
		if a.PlaylistID == id {
			a.cancel()
		}
	}
	if removeFiles {
		tracks, err := e.store.Tracks(`WHERE playlist_id=? AND file<>''`, id)
		if err != nil {
			return err
		}
		for _, t := range tracks {
			var others int
			_ = e.store.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE file=? AND playlist_id<>?`, t.File, id).Scan(&others)
			if others > 0 {
				continue
			}
			full := filepath.Join(e.downloads, t.File)
			stem := strings.TrimSuffix(full, filepath.Ext(full))
			for _, path := range []string{full, stem + ".jpg", stem + ".nfo", stem + ".info.json"} {
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					log.Print(err)
				}
			}
		}
	}
	return e.store.DeletePlaylist(id)
}
