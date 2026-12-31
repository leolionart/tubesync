# yt-playlist-sync

Tải nhạc (chỉ audio) từ playlist YouTube về ổ cứng, định kỳ, có giao diện web
xem đang tải đến đâu. Một binary Go + `yt-dlp` + `ffmpeg`, chạy bằng docker compose.

- Quét theo lịch hoặc bấm **Đồng bộ**; chỉ tải bài chưa có.
- Tiến độ trực tiếp, danh sách lỗi, thử lại, bỏ qua từng bài.
- Nhúng tag và ảnh bìa vào file; lưu kèm `.jpg`, `cover.jpg`, tuỳ chọn `.nfo` và `.info.json`.
- Cắt đoạn quảng cáo, intro... bằng SponsorBlock.
- Tiếp quản dữ liệu TubeSync cũ, **không tải lại** những bài đã có.
- Không bao giờ tự xoá nhạc. Bài bị gỡ khỏi playlist vẫn được giữ.

## Cài đặt

```bash
cd yt-playlist-sync
cp .env.example .env    # điền APP_PASSWORD, PUID, PGID, MUSIC_DIR
docker compose up -d
```

Mở `http://<máy chủ>:8080`.

Image nằm trên GHCR. Nếu package đang để private, đăng nhập một lần trên máy chủ
bằng token có quyền `read:packages`:

```bash
docker login ghcr.io -u <tài khoản GitHub>
```

| Biến | Ý nghĩa |
| --- | --- |
| `MUSIC_DIR` | Thư mục nhạc trên máy chủ (chứa `audio/`) |
| `PUID`, `PGID` | Chủ sở hữu file nhạc (`id` trên máy chủ) |
| `APP_USER`, `APP_PASSWORD` | Đăng nhập giao diện |
| `DOWNLOAD_DELAY_SECONDS` | Nghỉ giữa hai bài (mặc định 10) |
| `TUBESYNC_CONFIG_DIR` | Thư mục `/config` của TubeSync cũ, chỉ cần khi nhập |

## Chuyển từ TubeSync

Chỉ hỗ trợ TubeSync dùng **SQLite** (mặc định, file `db.sqlite3`).

1. Sao lưu thư mục config và thư mục nhạc.
2. Dừng TubeSync: `docker compose stop tubesync`. Không chạy song song hai app.
3. Trong `.env`: `MUSIC_DIR` là thư mục TubeSync đang gắn vào `/downloads`,
   `TUBESYNC_CONFIG_DIR` là thư mục đang gắn vào `/config`.
   Dùng cùng `PUID`/`PGID` với TubeSync.
4. `docker compose up -d`, mở giao diện, bấm **Nhập từ TubeSync**.
5. Xem trước: cột **Thiếu file** phải bằng 0. Nếu không, `MUSIC_DIR` đang sai.
6. Bấm **Nhập dữ liệu**. App tự chuyển sang tạm dừng.
7. Bấm **Đồng bộ tất cả**, chờ quét xong, xem số bài **chờ tải**. Số này chỉ nên
   gồm bài mới và bài TubeSync chưa tải.
8. Bấm **Tiếp tục tải**.

Database cũ được gắn chỉ đọc và app làm việc trên bản sao.

### Giữ lại gì

- Cấu trúc thư mục và tên file: bài mới đặt tên giống TubeSync, nằm cạnh bài cũ.
- Cài đặt từng nguồn: codec, mẫu tên file, lịch quét, lọc theo tên/độ dài/ngày, SponsorBlock.
- Trạng thái từng bài: đã tải, đã bỏ qua, đang chờ.
- Metadata: tiêu đề, người đăng, ngày đăng, mô tả, thể loại.

### Bổ sung cover cho nhạc cũ

TubeSync mặc định không nhúng tag và ảnh bìa vào file. Nút **Bổ sung cover** ghi
thêm phần còn thiếu vào file cũ (không tải lại audio, không ghi đè tag đã có) và
thay ảnh `.jpg` nhỏ bằng ảnh cỡ đầy đủ. Thao tác này **sửa file nhạc**, hãy sao
lưu trước.

### Không chuyển sang

- Tự xoá bài cũ hoặc bài bị gỡ khỏi playlist.
- Nguồn video, đồng bộ Plex/Jellyfin.
- Database MariaDB/PostgreSQL.
- Cookie: tải lên lại trong phần cài đặt của giao diện.

## Khi YouTube chặn

- Cập nhật image (workflow build lại hằng tuần với `yt-dlp` mới nhất):
  `docker compose pull && docker compose up -d`
- "Sign in to confirm you're not a bot": tải cookie lên trong giao diện, hoặc bật
  dịch vụ PO token trong `.env`:

  ```
  COMPOSE_PROFILES=pot
  POT_BASE_URL=http://pot:4416
  ```

## Phát triển

```bash
docker build -t yt-playlist-sync:local .   # build giao diện, go vet, go test
IMAGE=yt-playlist-sync:local docker compose up -d
```

`testdata/tubesync.*` do chính TubeSync sinh ra (`scripts/tubesync_fixture.py`),
dùng để kiểm tra việc nhập dữ liệu và đặt tên file khớp từng byte.

Đặt app sau reverse proxy có HTTPS nếu truy cập từ Internet: đăng nhập dùng basic auth.
