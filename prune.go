package main

// Deletes songs which were taken out of their playlist. Files go to a trash
// folder first, and nothing is deleted unless the playlist is known in full.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	trashFolder = ".trash" // hidden, so players and indexFiles skip it
	trashDays   = 30
	trashFormat = "2006-01-02_150405"
)

func (e *Engine) DeleteRemoved() bool { return e.store.Setting("deleteRemoved", "0") == "1" }

// complete tells a full listing from a cut off one. YouTube says how many
// videos a playlist has, private and deleted ones included.
func (l Listing) complete() bool { return len(l.Entries) > 0 && len(l.Entries) >= l.Count }

func (l Listing) has(videoID string) bool {
	for _, entry := range l.Entries {
		if entry.ID == videoID {
			return true
		}
	}
	return false
}

// prune runs after a successful scan and returns what to tell the user.
func (e *Engine) prune(ctx context.Context, p Playlist, listing Listing) (string, error) {
	if !e.DeleteRemoved() {
		return "", nil
	}
	tracks, err := e.store.Tracks(`WHERE playlist_id=? AND status=? AND file<>''`, p.ID, statusDone)
	if err != nil {
		return "", err
	}
	var gone []Track
	for _, t := range tracks {
		if t.Removed {
			gone = append(gone, t)
		}
	}
	if len(gone) == 0 {
		return "", nil
	}
	if !listing.complete() {
		return "YouTube trả về danh sách thiếu, chưa xoá bài nào.", nil
	}
	if len(gone) > 10 && len(gone)*5 > len(tracks) {
		return fmt.Sprintf("%d bài biến mất khỏi playlist cùng lúc nên chưa xoá. Xem nhóm “Đã bỏ khỏi playlist” rồi tự xoá nếu đúng.", len(gone)), nil
	}
	// ask again: a song has to be missing from two answers
	again, err := e.yt.List(ctx, p.Options.URL)
	if err != nil || !again.complete() {
		return "Không kiểm tra lại được playlist, chưa xoá bài nào.", ctx.Err()
	}
	var names []string
	for _, t := range gone {
		if listing.has(t.VideoID) || again.has(t.VideoID) {
			continue
		}
		if err := e.DeleteTrack(t.ID); err != nil {
			return "", err
		}
		names = append(names, firstNonEmpty(t.Title, t.VideoID))
	}
	if len(names) == 0 {
		return "", nil
	}
	more := ""
	if len(names) > 3 {
		more = "…"
	}
	return fmt.Sprintf("Đã xoá %d bài đã bỏ khỏi playlist: %s%s", len(names), strings.Join(names[:min(3, len(names))], ", "), more), nil
}

// DeleteTrack forgets a song which was taken out of its playlist, and moves its
// file to the trash unless another playlist still wants it.
func (e *Engine) DeleteTrack(id int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Track(id)
	if err != nil {
		return err
	}
	if !t.Removed || t.Status != statusDone {
		return errors.New("bài này vẫn còn trong playlist")
	}
	others, err := e.store.Tracks(`WHERE id<>? AND (file=? OR (removed=0 AND status IN (?,?)))`, t.ID, t.File, statusDuplicate, statusPending)
	if err != nil {
		return err
	}
	keep := false
	for _, other := range others {
		if t.File != "" && other.File == t.File {
			keep = true
			continue
		}
		// left out because of this file: it takes the file over
		if (other.VideoID == t.VideoID || (other.Status == statusDuplicate && sameSong(other, t))) && e.useFile(&other, t) {
			if err := e.store.SaveTrack(&other); err != nil {
				return err
			}
			keep = true
		}
	}
	if !keep && t.File != "" {
		if err := e.trash(t.File); err != nil {
			return err
		}
	}
	return e.store.DeleteTrack(t.ID)
}

func (e *Engine) trash(file string) error {
	if !filepath.IsLocal(file) {
		return fmt.Errorf("đường dẫn không hợp lệ: %q", file)
	}
	to := filepath.Join(e.downloads, trashFolder, time.Now().Format(trashFormat))
	stem := strings.TrimSuffix(file, filepath.Ext(file))
	for _, name := range []string{file, stem + ".jpg", stem + ".nfo", stem + ".info.json"} {
		from := filepath.Join(e.downloads, name)
		if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.MkdirAll(filepath.Join(to, filepath.Dir(name)), 0o755); err != nil {
			return err
		}
		if err := os.Rename(from, filepath.Join(to, name)); err != nil {
			return err
		}
	}
	log.Printf("moved to the trash: %s", file)
	return nil
}

// emptyTrash removes what has been in the trash for long enough.
func (e *Engine) emptyTrash(now time.Time) {
	entries, err := os.ReadDir(filepath.Join(e.downloads, trashFolder))
	if err != nil {
		return
	}
	for _, entry := range entries {
		// only folders named by trash, never anything the user put there
		day, err := time.ParseInLocation(trashFormat, entry.Name(), time.Local)
		if err != nil || !entry.IsDir() || now.Sub(day) < trashDays*24*time.Hour {
			continue
		}
		if err := os.RemoveAll(filepath.Join(e.downloads, trashFolder, entry.Name())); err != nil {
			log.Print(err)
		}
	}
}
