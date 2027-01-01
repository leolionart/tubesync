package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type YtDlp struct {
	Path     string
	Cookies  string // used when the file exists
	CacheDir string
	PotURL   string
}

type Entry struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Duration float64 `json:"duration"`
	Uploader string  `json:"uploader"`
	Channel  string  `json:"channel"`
}

type Listing struct {
	Title      string  `json:"title"`
	Count      int     `json:"playlist_count"` // 0 when YouTube does not say
	Entries    []Entry `json:"entries"`
	Thumbnails []struct {
		URL    string `json:"url"`
		Height int    `json:"height"`
	} `json:"thumbnails"`
}

type Progress struct {
	Stage   string  `json:"stage"` // preparing, downloading, processing
	Step    string  `json:"step"`
	Percent float64 `json:"percent"`
	Done    int64   `json:"done"`
	Total   int64   `json:"total"`
	Speed   float64 `json:"speed"`
	ETA     float64 `json:"eta"`
}

func (y *YtDlp) command(ctx context.Context, args ...string) (*exec.Cmd, func(), error) {
	base := []string{"--no-colors", "--cache-dir", y.CacheDir}
	cleanup := func() {}
	if data, err := os.ReadFile(y.Cookies); err == nil && y.Cookies != "" {
		// yt-dlp writes cookies back, so every run gets its own copy
		f, err := os.CreateTemp("", "cookies-*.txt")
		if err != nil {
			return nil, cleanup, err
		}
		_, err = f.Write(data)
		f.Close()
		cleanup = func() { os.Remove(f.Name()) }
		if err != nil {
			return nil, cleanup, err
		}
		base = append(base, "--cookies", f.Name())
	}
	if y.PotURL != "" {
		base = append(base, "--extractor-args", "youtubepot-bgutilhttp:base_url="+y.PotURL)
	}
	cmd := exec.CommandContext(ctx, y.Path, append(base, args...)...)
	// cancelling has to take ffmpeg down too
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	return cmd, cleanup, nil
}

type tail struct{ lines []string }

func (t *tail) Write(p []byte) (int, error) {
	for _, line := range strings.Split(string(p), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			t.lines = append(t.lines, line)
		}
	}
	if len(t.lines) > 40 {
		t.lines = t.lines[len(t.lines)-40:]
	}
	return len(p), nil
}

func (t *tail) err(fallback error) error {
	for i := len(t.lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(t.lines[i], "ERROR:") {
			return errors.New(cutBytes(t.lines[i], 500, false))
		}
	}
	if len(t.lines) > 0 {
		return fmt.Errorf("%w: %s", fallback, cutBytes(t.lines[len(t.lines)-1], 500, false))
	}
	return fallback
}

func (y *YtDlp) Version(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, y.Path, "--version").Output()
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}

func (y *YtDlp) List(ctx context.Context, url string) (Listing, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var listing Listing
	cmd, cleanup, err := y.command(ctx, "--flat-playlist", "-J",
		// otherwise a cut off list is only worth a warning
		"--extractor-args", "youtube:raise_incomplete_data", "--", url)
	defer cleanup()
	if err != nil {
		return listing, err
	}
	errs := &tail{}
	cmd.Stderr = errs
	out, err := cmd.Output()
	if err != nil {
		return listing, errs.err(err)
	}
	return listing, json.Unmarshal(out, &listing)
}

type DownloadRequest struct {
	URL, Dir string
	Options  Options
}

func downloadArgs(r DownloadRequest) []string {
	o := r.Options
	format := "ba[acodec^=opus]/ba/b"
	codec := "opus"
	if o.Codec == "m4a" {
		format, codec = "ba[acodec^=mp4a]/ba/b", "m4a"
	}
	args := []string{
		"--newline", "--progress", "--no-simulate", "--no-playlist", "--no-mtime",
		"--progress-template", "download:PROG %(progress)j",
		"--progress-template", "postprocess:POST %(progress)j",
		"-f", format, "-x", "--audio-format", codec,
		"--write-info-json", "--write-thumbnail", "--convert-thumbnails", "jpg",
		"--paths", r.Dir, "-o", "%(id)s.%(ext)s",
	}
	if o.EmbedMetadata {
		args = append(args, "--embed-metadata", "--embed-chapters")
	}
	if o.EmbedCover {
		args = append(args, "--embed-thumbnail")
	}
	if o.SponsorBlock != "" {
		args = append(args, "--sponsorblock-mark", "all,-chapter",
			"--sponsorblock-remove", o.SponsorBlock, "--force-keyframes-at-cuts")
	}
	if o.CapDays > 0 {
		args = append(args, "--dateafter", fmt.Sprintf("now-%ddays", o.CapDays))
	}
	return append(args, "--", r.URL)
}

// Download fetches the audio, its info.json and its cover into r.Dir.
func (y *YtDlp) Download(ctx context.Context, r DownloadRequest, report func(func(*Progress))) error {
	cmd, cleanup, err := y.command(ctx, downloadArgs(r)...)
	defer cleanup()
	if err != nil {
		return err
	}
	errs := &tail{}
	cmd.Stderr = errs
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for lines.Scan() {
		parseProgress(lines.Text(), report)
	}
	_, _ = io.Copy(io.Discard, stdout)
	if err := cmd.Wait(); err != nil {
		return errs.err(err)
	}
	return nil
}

func parseProgress(line string, report func(func(*Progress))) {
	if data, ok := strings.CutPrefix(line, "PROG "); ok {
		var p struct {
			Downloaded float64 `json:"downloaded_bytes"`
			Total      float64 `json:"total_bytes"`
			Estimate   float64 `json:"total_bytes_estimate"`
			Speed      float64 `json:"speed"`
			ETA        float64 `json:"eta"`
		}
		if json.Unmarshal([]byte(data), &p) != nil {
			return
		}
		total := p.Total
		if total == 0 {
			total = p.Estimate
		}
		report(func(s *Progress) {
			s.Stage, s.Step = "downloading", ""
			s.Done, s.Total, s.Speed, s.ETA = int64(p.Downloaded), int64(total), p.Speed, p.ETA
			if total > 0 {
				s.Percent = min(100, 100*p.Downloaded/total)
			}
		})
	} else if data, ok := strings.CutPrefix(line, "POST "); ok {
		var p struct {
			Postprocessor string `json:"postprocessor"`
		}
		if json.Unmarshal([]byte(data), &p) == nil {
			report(func(s *Progress) { s.Stage, s.Step = "processing", p.Postprocessor })
		}
	}
}

// Info is the part of yt-dlp's info.json which is used.
type Info struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Uploader      string   `json:"uploader"`
	UploadDate    string   `json:"upload_date"`
	Description   string   `json:"description"`
	Categories    []string `json:"categories"`
	Duration      float64  `json:"duration"`
	Thumbnail     string   `json:"thumbnail"`
	PlaylistTitle string   `json:"playlist_title"`
}

func readInfo(dir, videoID string) (Info, error) {
	var info Info
	data, err := os.ReadFile(filepath.Join(dir, videoID+".info.json"))
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(data, &info)
}
