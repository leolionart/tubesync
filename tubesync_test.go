package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testdata/tubesync* were produced by TubeSync itself (scripts/tubesync_fixture.py):
// a current version, and 0.13.7 which named files differently.
var releases = []struct {
	fixture string
	legacy  bool
}{{"tubesync", false}, {"tubesync013", true}}

type fixtureFile struct {
	Source, Codec, Template, Folder, Video, Title, Uploader, Date, File string
	Order                                                               int
}

func fixture(t *testing.T, name string) []fixtureFile {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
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
	for _, release := range releases {
		for _, f := range fixture(t, release.fixture) {
			date, _ := time.Parse("20060102", f.Date)
			name, err := fileName(f.Template, nameFields{
				Source: f.Source, Title: f.Title, VideoID: f.Video, Uploader: f.Uploader,
				Codec: f.Codec, Date: date, Order: f.Order, Legacy: release.legacy,
			})
			if got := filepath.Join(f.Folder, name); err != nil || got != f.File {
				t.Errorf("%s %q\n got  %s\n want %s\n %v", release.fixture, f.Title, got, f.File, err)
			}
		}
	}
}

func TestImportRealTubeSyncDatabase(t *testing.T) {
	for _, release := range releases {
		t.Run(release.fixture, func(t *testing.T) { importRelease(t, release.fixture, release.legacy) })
	}
}

func importRelease(t *testing.T, name string, legacy bool) {
	e := testEngine(t)
	files := fixture(t, name)
	for _, f := range files {
		write(t, filepath.Join(e.downloads, f.File), "audio")
	}
	report, err := e.Import("testdata/"+name+".sqlite3", true)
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
	playlists, err := e.store.Playlists()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range playlists {
		if p.Options.LegacyNames != legacy {
			t.Errorf("%s: legacyNames = %v", p.Name, p.Options.LegacyNames)
		}
	}
}
