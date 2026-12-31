<p align="center">
  <img src="web/logo.svg" width="96" alt="">
</p>

<h1 align="center">yt-playlist-sync</h1>

<p align="center">
  Tự động tải nhạc (chỉ audio) từ playlist YouTube / YouTube Music về ổ cứng của bạn,<br>
  có giao diện web để xem đang tải đến đâu. Chạy bằng docker compose.
</p>

![Giao diện tổng quan: số bài theo trạng thái, bài đang tải, playlist và bài vừa tải xong](docs/dashboard.png)

## Tính năng

- Quét theo lịch hoặc bấm **Đồng bộ**, chỉ tải bài chưa có.
- Tiến độ trực tiếp, danh sách lỗi, thử lại và bỏ qua từng bài.
- Nhúng tag và ảnh bìa vào file; lưu kèm `.jpg`, `cover.jpg`, tuỳ chọn `.nfo` và `.info.json`.
- Cắt đoạn quảng cáo, intro... bằng SponsorBlock.
- Tiếp quản dữ liệu TubeSync cũ, **không tải lại** những bài đã có.
- Không bao giờ tự xoá nhạc: bài bị gỡ khỏi playlist vẫn được giữ.

## Giao diện

| Danh sách bài hát | Cài đặt từng playlist |
| --- | --- |
| ![Danh sách bài hát của một playlist, tìm kiếm và lọc theo trạng thái](docs/tracks.png) | ![Cài đặt playlist: định dạng, lịch, mẫu tên file, tag, cover](docs/settings.png) |

| Xem trước khi nhập từ TubeSync | Điện thoại, chế độ tối |
| --- | --- |
| ![Xem trước dữ liệu TubeSync: số bài đã có file, thiếu file, bỏ qua, chờ tải](docs/import.png) | <img src="docs/mobile-dark.png" width="260" alt="Giao diện trên điện thoại ở chế độ tối"> |

## Cài đặt

Máy chủ Linux x86_64 có Docker và Docker Compose. Chỉ cần hai file,
[`compose.yaml`](compose.yaml) và [`.env.example`](.env.example):

```bash
mkdir yt-playlist-sync && cd yt-playlist-sync
curl -fLO https://raw.githubusercontent.com/leolionart/tubesync/main/compose.yaml
curl -fL -o .env https://raw.githubusercontent.com/leolionart/tubesync/main/.env.example
nano .env               # điền APP_PASSWORD, PUID, PGID, MUSIC_DIR
docker compose up -d
```

Mở `http://<máy chủ>:8080`, đăng nhập, dán link playlist rồi bấm **Thêm**.

### Cấu hình trong `.env`

| Biến | Mặc định | Ý nghĩa |
| --- | --- | --- |
| `APP_PASSWORD` | (bắt buộc) | Mật khẩu giao diện |
| `APP_USER` | `admin` | Tên đăng nhập |
| `PORT` | `8080` | Cổng trên máy chủ |
| `TZ` | `Asia/Ho_Chi_Minh` | Múi giờ |
| `PUID`, `PGID` | `1000` | Chủ sở hữu file nhạc (xem bằng lệnh `id`) |
| `UMASK` | `022` | Quyền của file mới |
| `MUSIC_DIR` | `./music` | Thư mục nhạc, bên trong có `audio/` |
| `DATA_DIR` | `./data` | Database, cookie và cache của app |
| `TUBESYNC_CONFIG_DIR` | `./tubesync-config` | Thư mục `/config` của TubeSync cũ, chỉ cần khi nhập |
| `DOWNLOAD_DELAY_SECONDS` | `10` | Số giây nghỉ giữa hai bài |
| `COMPOSE_PROFILES`, `POT_BASE_URL` | (trống) | Bật dịch vụ PO token, xem [Khi YouTube chặn](#khi-youtube-chặn) |

Nếu truy cập từ Internet, hãy đặt app sau reverse proxy có HTTPS (đăng nhập dùng basic auth).

### Cập nhật

```bash
docker compose pull && docker compose up -d
```

Image được build lại hằng tuần với `yt-dlp` mới nhất.

## Chuyển từ TubeSync

Chỉ hỗ trợ TubeSync dùng **SQLite** (mặc định, file `db.sqlite3`).

1. Sao lưu thư mục config và thư mục nhạc.
2. Dừng TubeSync. Không chạy song song hai app.
3. Trong `.env`: `MUSIC_DIR` là thư mục TubeSync đang gắn vào `/downloads`,
   `TUBESYNC_CONFIG_DIR` là thư mục đang gắn vào `/config`.
   Dùng cùng `PUID`/`PGID` với TubeSync.
4. `docker compose up -d`, mở giao diện, bấm **Nhập từ TubeSync**.
5. Xem trước: ô **Thiếu file** phải bằng 0. Nếu không, `MUSIC_DIR` đang sai.
6. Bấm **Nhập dữ liệu**. App tự chuyển sang tạm dừng.
7. Bấm **Đồng bộ tất cả**, chờ quét xong, xem số bài **Chờ tải**. Số này chỉ nên
   gồm bài mới và bài TubeSync chưa tải.
8. Bấm **Tiếp tục**.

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

Với lỗi "Sign in to confirm you're not a bot":

- Cập nhật image (xem [Cập nhật](#cập-nhật)).
- Tải cookie lên trong phần cài đặt của giao diện.
- Hoặc bật dịch vụ PO token trong `.env`, rồi chạy lại `docker compose up -d`:

  ```
  COMPOSE_PROFILES=pot
  POT_BASE_URL=http://pot:4416
  ```

## Phát triển

Một binary Go, `yt-dlp` + `ffmpeg`, SQLite; giao diện dùng Material 3
([M3E](https://github.com/matraic/m3e)), Alpine.js và Tailwind CSS.

```bash
docker build -t yt-playlist-sync:local .   # build giao diện, go vet, go test
IMAGE=yt-playlist-sync:local docker compose up -d
```

`testdata/tubesync.*` do chính TubeSync sinh ra (`scripts/tubesync_fixture.py`),
dùng để kiểm tra việc nhập dữ liệu và đặt tên file giống hệt bản cũ.

## Giấy phép

[AGPL-3.0](LICENSE). Dự án này thay thế bản TubeSync trước đây trong cùng repo và
chuyển lại logic đặt tên file của [TubeSync](https://github.com/meeb/tubesync).
