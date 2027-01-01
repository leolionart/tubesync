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
- Chống tải trùng: một video nằm trong nhiều playlist chỉ lưu một file, ở thư mục của
  playlist tải nó trước. Cùng một bài đăng ở video khác (MV, audio…) được đánh dấu
  **trùng** nếu cùng tên và lệch không quá 5 giây; vẫn bấm **Tải** được, hoặc tắt
  trong phần cài đặt. File trùng đã có sẵn trên ổ không bị xoá.
- Mục **Không tải** gom mọi bài bị bỏ qua, trùng, bị lọc, thiếu file; xem lý do và tải
  lại từng bài hoặc cả loạt.
- Video gốc bị gỡ hoặc ngừng phát: tự tìm bản khác cùng tên, cùng ca sĩ, lệch không quá
  5 giây (không lấy remix, live, cover). Không đủ chắc thì bấm **Tìm bản khác** để tự chọn.
- Nhúng tag và ảnh bìa vào file; lưu kèm `.jpg`, `cover.jpg`, tuỳ chọn `.nfo` và `.info.json`.
- Cắt đoạn quảng cáo, intro... bằng SponsorBlock.
- Tiếp quản dữ liệu TubeSync cũ, **không tải lại** những bài đã có.
- Xoá bài đã bỏ khỏi playlist khi đồng bộ (mặc định tắt, bật trong phần cài đặt). Chỉ xoá
  khi lấy được đủ playlist hai lần liên tiếp và cả hai lần đều không có bài đó. File vào
  thư mục `.trash` trong thư mục nhạc và được giữ 30 ngày.

## Giao diện

| Danh sách bài hát | Cài đặt từng playlist |
| --- | --- |
| ![Danh sách bài hát của một playlist, tìm kiếm và lọc theo trạng thái](docs/tracks.png) | ![Cài đặt playlist: định dạng, lịch, mẫu tên file, tag, cover](docs/settings.png) |

| Xem trước khi nhập từ TubeSync | Điện thoại, chế độ tối |
| --- | --- |
| ![Xem trước dữ liệu TubeSync: số bài đã có file, thiếu file, bỏ qua, chờ tải](docs/import.png) | <img src="docs/mobile-dark.png" width="260" alt="Giao diện trên điện thoại ở chế độ tối"> |

## Cài đặt

Dán vào `compose.yaml`, sửa ba đường dẫn bên trái cho đúng máy chủ của bạn:

```yaml
services:
  yt-playlist-sync:
    image: ghcr.io/leolionart/yt-playlist-sync:latest
    container_name: yt-playlist-sync
    restart: unless-stopped
    ports:
      - 4848:8080
    volumes:
      - /volume1/docker/config/yt-playlist-sync:/data   # dữ liệu của app
      - /volume2/Download/youtube:/downloads            # thư mục nhạc
      - /volume1/docker/config/tubesync:/tubesync:ro    # TubeSync cũ, chỉ để nhập dữ liệu
    environment:
      - TZ=Asia/Saigon
      - PUID=1000
      - PGID=1000
```

```bash
mkdir -p /volume1/docker/config/yt-playlist-sync
docker compose up -d
```

Mở `http://<máy chủ>:4848`, dán link playlist rồi bấm **Thêm**. Đang dùng TubeSync
thì làm theo mục [Chuyển từ TubeSync](#chuyển-từ-tubesync) trước khi thêm playlist.

Cập nhật (image được build lại hằng tuần với `yt-dlp` mới nhất):

```bash
docker compose pull && docker compose up -d
```

### Tuỳ chọn thêm

Không bắt buộc, thêm vào `environment` khi cần:

| Biến | Ý nghĩa |
| --- | --- |
| `APP_PASSWORD` | Đặt mật khẩu cho giao diện (tên đăng nhập `admin`, đổi bằng `APP_USER`) |
| `DOWNLOAD_DELAY_SECONDS` | Số giây nghỉ giữa hai bài, mặc định 10 |
| `UMASK` | Quyền của file mới, mặc định `022` |

Mặc định giao diện **không có mật khẩu**: ai vào được cổng 4848 đều điều khiển
được app, kể cả xoá playlist kèm file. Nếu mở ra Internet, hãy đặt `APP_PASSWORD`
và dùng reverse proxy có HTTPS.

## Chuyển từ TubeSync

Chỉ hỗ trợ TubeSync dùng **SQLite** (mặc định, file `db.sqlite3`).

1. Sao lưu thư mục config và thư mục nhạc.
2. Dừng TubeSync (`docker stop tubesync`) và bỏ service cũ khỏi compose.
   Không chạy song song hai app.
3. Trong compose mới: `/downloads` giữ đúng thư mục TubeSync đang dùng,
   `/tubesync` trỏ vào thư mục `/config` của TubeSync, `PUID`/`PGID` như cũ.
4. `docker compose up -d`, mở giao diện, bấm **Nhập từ TubeSync**.
5. Xem trước: ô **Thiếu file** phải bằng 0. Nếu không, đường dẫn `/downloads` đang sai.
6. Bấm **Nhập dữ liệu**. App tự chuyển sang tạm dừng.
7. Bấm **Đồng bộ tất cả**, chờ quét xong, xem số bài **Chờ tải**. Số này chỉ nên
   gồm bài mới và bài TubeSync chưa tải.
8. Bấm **Tiếp tục**.

Database cũ được gắn chỉ đọc và app làm việc trên bản sao. Nhập xong có thể bỏ dòng
`/tubesync` khỏi compose.

Đã thử với TubeSync `v0.13.7` và bản mới. Hai bản đặt tên file khác nhau
(`v0.13.7` bỏ dấu tiếng Việt), app tự nhận ra và đặt tên bài mới theo đúng bản bạn
đang dùng.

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

- Cài đặt tự xoá: bật lại trong phần cài đặt nếu cần. Không có tự xoá theo tuổi bài.
- Nguồn video, đồng bộ Plex/Jellyfin.
- Database MariaDB/PostgreSQL.
- Cookie: tải lên lại trong phần cài đặt của giao diện.

## Khi YouTube chặn

Với lỗi "Sign in to confirm you're not a bot":

- Cập nhật image (xem [Cập nhật](#cập-nhật)).
- Tải cookie lên trong phần cài đặt của giao diện.
- Hoặc chạy thêm dịch vụ PO token: thêm service dưới đây vào compose, và thêm
  `- POT_BASE_URL=http://pot:4416` vào `environment` của app.

```yaml
  pot:
    image: brainicism/bgutil-ytdlp-pot-provider:2.0.2
    restart: unless-stopped
    init: true
```

## Phát triển

Một binary Go, `yt-dlp` + `ffmpeg`, SQLite; giao diện dùng Material 3
([M3E](https://github.com/matraic/m3e)), Alpine.js và Tailwind CSS.

```bash
docker build -t yt-playlist-sync:local .   # build giao diện, go vet, go test
docker run --rm -p 8080:8080 -v "$PWD/data:/data" -v "$PWD/music:/downloads" yt-playlist-sync:local
```

`testdata/tubesync.*` do chính TubeSync sinh ra (`scripts/tubesync_fixture.py`),
dùng để kiểm tra việc nhập dữ liệu và đặt tên file giống hệt bản cũ.

## Giấy phép

[AGPL-3.0](LICENSE). Dự án này thay thế bản TubeSync trước đây trong cùng repo và
chuyển lại logic đặt tên file của [TubeSync](https://github.com/meeb/tubesync).
