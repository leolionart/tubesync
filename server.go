package main

import (
	"bytes"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

type Server struct {
	engine     *Engine
	user       string
	password   string
	tubesyncDB string
	ytVersion  string
}

var listPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)
var channelPattern = regexp.MustCompile(`^/(@[^/]+|(?:channel|c|user)/[^/]+)(?:/videos)?/?$`)

// parseSource turns what the user pasted into a YouTube URL which is safe to
// hand to yt-dlp.
func parseSource(raw string) (key, address string, err error) {
	invalid := errors.New("hãy dán link playlist YouTube (có list=...) hoặc link kênh")
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", invalid
	}
	if !slices.Contains([]string{"youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be"}, strings.ToLower(u.Host)) {
		return "", "", invalid
	}
	if list := u.Query().Get("list"); list != "" {
		if !listPattern.MatchString(list) {
			return "", "", invalid
		}
		return list, "https://www.youtube.com/playlist?list=" + list, nil
	}
	if m := channelPattern.FindStringSubmatch(u.Path); m != nil {
		channel := url.URL{Scheme: "https", Host: "www.youtube.com", Path: "/" + m[1] + "/videos"}
		return m[1], channel.String(), nil
	}
	return "", "", invalid
}

func validateOptions(o *Options) error {
	if o.Codec != "m4a" {
		o.Codec = "opus"
	}
	if o.Template == "" {
		o.Template = defaultTemplate
	}
	if _, err := fileName(o.Template, nameFields{Source: "a", Title: "a", VideoID: "a", Uploader: "a", PlaylistTitle: "a", Order: 1}); err != nil {
		return err
	}
	if !strings.Contains(o.Template, "{key}") && !strings.Contains(o.Template, "{title") {
		return errors.New("mẫu tên file phải có {title} hoặc {key}")
	}
	if o.FilterText != "" {
		if _, err := regexp.Compile(o.FilterText); err != nil {
			return fmt.Errorf("bộ lọc tiêu đề không hợp lệ: %w", err)
		}
	}
	if o.SponsorBlock != "" {
		o.SponsorBlock = parseCategories(o.SponsorBlock)
	}
	o.Interval, o.MinSeconds = max(0, o.Interval), max(0, o.MinSeconds)
	o.MaxSeconds, o.CapDays = max(0, o.MaxSeconds), max(0, o.CapDays)
	return nil
}

type playlistState struct {
	Playlist
	Counts   map[string]int `json:"counts"`
	Removed  int            `json:"removed"`
	Scanning bool           `json:"scanning"`
	Queued   bool           `json:"queued"`
	Notice   string         `json:"notice"`
}

type trackSummary struct {
	Track
	Playlist string `json:"playlist"`
}

func (s *Server) state() (map[string]any, error) {
	e := s.engine
	playlists, err := e.store.Playlists()
	if err != nil {
		return nil, err
	}
	counts := map[int64]map[string]int{}
	removed := map[int64]int{}
	rows, err := e.store.db.Query(`SELECT playlist_id, status, removed, COUNT(*) FROM tracks GROUP BY 1,2,3`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var status string
		var gone bool
		var n int
		if err := rows.Scan(&id, &status, &gone, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if counts[id] == nil {
			counts[id] = map[string]int{}
		}
		if gone && status != statusDone {
			removed[id] += n
			continue
		}
		counts[id][status] += n
	}
	rows.Close()

	names := map[int64]string{}
	list := []playlistState{}
	total := map[string]int{}
	e.mu.Lock()
	active := []Active{}
	for _, a := range e.active {
		active = append(active, *a)
	}
	for _, p := range playlists {
		names[p.ID] = p.Name
		c := counts[p.ID]
		if c == nil {
			c = map[string]int{}
		}
		for status, n := range c {
			total[status] += n
		}
		list = append(list, playlistState{p, c, removed[p.ID], e.scanning == p.ID, slices.Contains(e.scans, p.ID), e.notices[p.ID]})
	}
	job := e.job
	e.mu.Unlock()
	slices.SortFunc(active, func(a, b Active) int { return int(a.TrackID - b.TrackID) })

	summaries := func(clause string, args ...any) ([]trackSummary, error) {
		tracks, err := e.store.Tracks(clause, args...)
		result := []trackSummary{}
		for _, t := range tracks {
			result = append(result, trackSummary{t, names[t.PlaylistID]})
		}
		return result, err
	}
	recent, err := summaries(`WHERE status=? AND downloaded_at>0 ORDER BY downloaded_at DESC LIMIT 10`, statusDone)
	if err != nil {
		return nil, err
	}
	failures, err := summaries(`WHERE error<>'' AND status IN (?,?) AND removed=0 ORDER BY retry_at DESC, id DESC LIMIT 20`, statusFailed, statusPending)
	if err != nil {
		return nil, err
	}
	aside, err := e.store.AsideCounts()
	if err != nil {
		return nil, err
	}
	cookies, _ := os.Stat(e.yt.Cookies)
	_, dbErr := os.Stat(s.tubesyncDB)
	return map[string]any{
		"paused": e.Paused(), "skipSimilar": e.SkipSimilar(), "deleteRemoved": e.DeleteRemoved(), "concurrency": e.Concurrency(), "ytdlp": s.ytVersion,
		"cookies": cookies != nil, "tubesync": dbErr == nil, "counts": total, "aside": aside,
		"playlists": list, "active": active, "job": job, "recent": recent, "errors": failures,
	}, nil
}

func reply(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		value = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(value)
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func body(r *http.Request, into any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(into)
}

func (s *Server) handler() http.Handler {
	e := s.engine
	mux := http.NewServeMux()
	ok := map[string]bool{"ok": true}

	static, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		state, err := s.state()
		reply(w, state, err)
	})
	mux.HandleFunc("GET /api/events", s.events)

	mux.HandleFunc("POST /api/playlists", func(w http.ResponseWriter, r *http.Request) {
		input := struct {
			URL     string  `json:"url"`
			Name    string  `json:"name"`
			Options Options `json:"options"`
		}{Options: defaultOptions()}
		err := body(r, &input)
		var p Playlist
		if err == nil {
			p.Key, input.Options.URL, err = parseSource(input.URL)
		}
		if err == nil {
			err = validateOptions(&input.Options)
		}
		if err == nil {
			p.Name, p.Options = firstNonEmpty(strings.TrimSpace(input.Name), p.Key), input.Options
			err = e.store.AddPlaylist(&p)
		}
		if err == nil {
			e.RequestScan(p.ID)
		}
		reply(w, p, err)
	})
	mux.HandleFunc("PUT /api/playlists/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := e.store.Playlist(pathID(r))
		if err == nil {
			input := struct {
				Options Options `json:"options"`
			}{p.Options}
			if err = body(r, &input); err == nil {
				input.Options.URL = p.Options.URL
				if err = validateOptions(&input.Options); err == nil {
					p.Options = input.Options
					err = e.store.SavePlaylist(p)
					e.Wake()
				}
			}
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("DELETE /api/playlists/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, ok, e.DeletePlaylist(pathID(r), r.URL.Query().Get("files") == "1"))
	})
	mux.HandleFunc("POST /api/playlists/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		_, err := e.store.Playlist(pathID(r))
		if err == nil {
			e.RequestScan(pathID(r))
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("POST /api/sync", func(w http.ResponseWriter, r *http.Request) {
		playlists, err := e.store.Playlists()
		for _, p := range playlists {
			e.RequestScan(p.ID)
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("GET /api/playlists/{id}/tracks", func(w http.ResponseWriter, r *http.Request) {
		like := "%" + r.URL.Query().Get("q") + "%"
		status := r.URL.Query().Get("status")
		tracks, err := e.store.Tracks(`WHERE playlist_id=? AND (?='' OR status=?) AND (title LIKE ? OR uploader LIKE ?) ORDER BY removed, position LIMIT 500`,
			pathID(r), status, status, like, like)
		reply(w, tracks, err)
	})
	mux.HandleFunc("GET /api/aside", func(w http.ResponseWriter, r *http.Request) {
		clause, known := asideGroups[r.URL.Query().Get("group")]
		if !known {
			reply(w, nil, errors.New("không có nhóm này"))
			return
		}
		playlists, err := e.store.Playlists()
		names := map[int64]string{}
		for _, p := range playlists {
			names[p.ID] = p.Name
		}
		list := []trackSummary{}
		if err == nil {
			var tracks []Track
			tracks, err = e.store.Tracks(`WHERE ` + clause + ` ORDER BY playlist_id, position`)
			for _, t := range tracks {
				list = append(list, trackSummary{t, names[t.PlaylistID]})
			}
		}
		reply(w, list, err)
	})
	mux.HandleFunc("POST /api/tracks/retry", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			IDs []int64 `json:"ids"`
		}
		err := body(r, &input)
		queued, refused := 0, ""
		for _, id := range input.IDs {
			if retryErr := e.Retry(id); retryErr != nil {
				refused = retryErr.Error()
			} else {
				queued++
			}
		}
		reply(w, map[string]any{"queued": queued, "refused": refused}, err)
	})
	// an id of 0 means every playlist
	mux.HandleFunc("POST /api/playlists/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		n, err := e.RetryFailed(pathID(r))
		reply(w, map[string]int{"queued": n}, err)
	})
	mux.HandleFunc("POST /api/playlists/{id}/repair", func(w http.ResponseWriter, r *http.Request) {
		reply(w, ok, e.StartRepair(pathID(r)))
	})
	mux.HandleFunc("POST /api/tracks/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		reply(w, ok, e.Retry(pathID(r)))
	})
	mux.HandleFunc("POST /api/tracks/delete", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			IDs []int64 `json:"ids"`
		}
		err := body(r, &input)
		deleted := 0
		for _, id := range input.IDs {
			if err == nil {
				if err = e.DeleteTrack(id); err == nil {
					deleted++
				}
			}
		}
		reply(w, map[string]int{"deleted": deleted}, err)
	})
	mux.HandleFunc("GET /api/tracks/{id}/alternatives", func(w http.ResponseWriter, r *http.Request) {
		t, err := e.store.Track(pathID(r))
		var list []Alternative
		if err == nil {
			list, err = e.Alternatives(r.Context(), t, r.URL.Query().Get("q"))
		}
		reply(w, map[string]any{"query": firstNonEmpty(r.URL.Query().Get("q"), searchQuery(t)), "list": list}, err)
	})
	mux.HandleFunc("POST /api/tracks/{id}/replace", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			VideoID string `json:"videoId"`
		}
		err := body(r, &input)
		if err == nil {
			err = e.Replace(pathID(r), input.VideoID)
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("POST /api/tracks/{id}/skip", func(w http.ResponseWriter, r *http.Request) {
		reply(w, ok, e.Skip(pathID(r)))
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Paused        *bool `json:"paused"`
			Concurrency   *int  `json:"concurrency"`
			SkipSimilar   *bool `json:"skipSimilar"`
			DeleteRemoved *bool `json:"deleteRemoved"`
		}
		err := body(r, &input)
		if err == nil && input.Paused != nil {
			value := "0"
			if *input.Paused {
				value = "1"
			}
			err = e.store.SetSetting("paused", value)
		}
		if err == nil && input.Concurrency != nil {
			err = e.store.SetSetting("concurrency", strconv.Itoa(*input.Concurrency))
		}
		if err == nil && input.SkipSimilar != nil {
			value := "0"
			if *input.SkipSimilar {
				value = "1"
			}
			err = e.store.SetSetting("skipSimilar", value)
		}
		if err == nil && input.DeleteRemoved != nil {
			value := "0"
			if *input.DeleteRemoved {
				value = "1"
			}
			err = e.store.SetSetting("deleteRemoved", value)
		}
		e.Wake()
		reply(w, ok, err)
	})
	mux.HandleFunc("PUT /api/cookies", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err == nil && !bytes.Contains(data, []byte("\t")) {
			err = errors.New("đây không phải file cookies.txt định dạng Netscape")
		}
		if err == nil {
			err = os.WriteFile(e.yt.Cookies, data, 0o600)
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("DELETE /api/cookies", func(w http.ResponseWriter, r *http.Request) {
		err := os.Remove(e.yt.Cookies)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		reply(w, ok, err)
	})
	mux.HandleFunc("GET /api/import", func(w http.ResponseWriter, r *http.Request) {
		report, err := e.Import(s.tubesyncDB, false)
		reply(w, report, err)
	})
	mux.HandleFunc("POST /api/import", func(w http.ResponseWriter, r *http.Request) {
		report, err := e.Import(s.tubesyncDB, true)
		reply(w, report, err)
	})

	protected := http.NewCrossOriginProtection().Handler(s.auth(mux))
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	root.Handle("/", protected)
	return root
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if s.password != "" {
			user, password, _ := r.BasicAuth()
			userOK := subtle.ConstantTimeCompare([]byte(user), []byte(s.user))
			passwordOK := subtle.ConstantTimeCompare([]byte(password), []byte(s.password))
			if userOK&passwordOK != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="yt-playlist-sync", charset="UTF-8"`)
				http.Error(w, "Cần đăng nhập", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// events streams the state to the page whenever it changes.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold the stream back
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var last []byte
	quiet := 0
	for {
		state, err := s.state()
		if err != nil {
			return
		}
		data, err := json.Marshal(state)
		if err != nil {
			return
		}
		quiet++
		if !bytes.Equal(data, last) {
			last, quiet = data, 0
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		} else if quiet >= 20 {
			quiet = 0
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.engine.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
