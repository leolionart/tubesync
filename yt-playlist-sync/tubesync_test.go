package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testdata/tubesync.* was produced by TubeSync itself (scripts/tubesync_fixture.py).
type fixtureFile struct {
	Source, Codec, Template, Folder, Video, Title, Uploader, Date, File string
	Order                                                               int
}

func fixture(t *testing.T) []fixtureFile {
	t.Helper()
	data, err := os.ReadFile("testdata/tubesync.json")
	if err != nil {
		t.Fatal(err)
	}
	var files []fixtureFile
	if err := json.Unmarshal(data, &files); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNamesMatchTubeSync(t *testing.T) {
	for _, f := range fixture(t) {
		date, _ := time.Parse("20060102", f.Date)
		name, err := fileName(f.Template, nameFields{
			Source: f.Source, Title: f.Title, VideoID: f.Video, Uploader: f.Uploader,
			Codec: f.Codec, Date: date, Order: f.Order,
		})
		if got := filepath.Join(f.Folder, name); err != nil || got != f.File {
			t.Errorf("%q\n got  %s\n want %s\n %v", f.Title, got, f.File, err)
		}
	}
}

func TestImportRealTubeSyncDatabase(t *testing.T) {
	e := testEngine(t)
	files := fixture(t)
	for _, f := range files {
		write(t, filepath.Join(e.downloads, f.File), "audio")
	}
	report, err := e.Import("testdata/tubesync.sqlite3", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Sources) != 2 {
		t.Fatalf("%+v", report)
	}
	for _, s := range report.Sources {
		if s.Done != len(files)/2 || s.Missing != 0 || s.Skipped != 2 || s.Pending != 1 {
			t.Errorf("%+v", s)
		}
	}
	got := byVideo(t, e)
	for _, f := range files {
		track := got[f.Video]
		if track.Status != statusDone || track.File != f.File {
			t.Errorf("%s: %s %q, want %q", f.Video, track.Status, track.File, f.File)
		}
		if track.Uploader != f.Uploader || track.Meta.UploadDate != f.Date || track.Meta.Description == "" {
			t.Errorf("%s lost metadata: %q %+v", f.Video, track.Uploader, track.Meta)
		}
	}
}
