package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func main() {
	address := env("LISTEN_ADDR", ":8080")
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		_, port, _ := net.SplitHostPort(address)
		client := http.Client{Timeout: 5 * time.Second}
		res, err := client.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	data := env("DATA_DIR", "/data")
	downloads := env("DOWNLOAD_DIR", "/downloads")
	for _, dir := range []string{data, downloads} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatal(err)
		}
		probe, err := os.CreateTemp(dir, ".write-*")
		if err != nil {
			log.Fatalf("không ghi được vào %s, kiểm tra PUID/PGID: %v", dir, err)
		}
		probe.Close()
		os.Remove(probe.Name())
	}
	store, err := openStore(filepath.Join(data, "app.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	yt := &YtDlp{
		Path:     env("YTDLP_PATH", "yt-dlp"),
		Cookies:  filepath.Join(data, "cookies.txt"),
		CacheDir: filepath.Join(data, "cache"),
		PotURL:   os.Getenv("POT_BASE_URL"),
	}
	engine := newEngine(store, yt, downloads)
	seconds, err := strconv.Atoi(env("DOWNLOAD_DELAY_SECONDS", "10"))
	if err != nil {
		seconds = 10
	}
	engine.delay = time.Duration(seconds) * time.Second
	engine.tagger = strings.Fields(env("TAG_COMMAND", "python3 -I /app/tag.py"))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app := &Server{
		engine: engine, user: env("APP_USER", "admin"), password: os.Getenv("APP_PASSWORD"),
		tubesyncDB: env("TUBESYNC_DB", "/tubesync/db.sqlite3"), ytVersion: yt.Version(ctx),
	}
	if app.password == "" {
		log.Print("CẢNH BÁO: chưa đặt APP_PASSWORD, ai vào được cổng này đều điều khiển được app")
	}
	engine.Start(ctx)

	server := &http.Server{Addr: address, Handler: app.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("yt-playlist-sync tại %s, yt-dlp %s, nhạc lưu ở %s", address, app.ytVersion, downloads)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	engine.Wait()
}
