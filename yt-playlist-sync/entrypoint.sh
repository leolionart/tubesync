#!/bin/sh
# Runs the app as PUID:PGID, so the music files belong to that user.
set -eu
PUID="${PUID:-1000}"
PGID="${PGID:-1000}"
umask "${UMASK:-022}"
mkdir -p /data /downloads
chown -R "$PUID:$PGID" /data
# only the top folder: the music library itself is never touched
if [ "$(stat -c %u /downloads)" = 0 ]; then
    chown "$PUID:$PGID" /downloads
fi
exec gosu "$PUID:$PGID" yt-playlist-sync "$@"
