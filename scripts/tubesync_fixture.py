'''
Builds testdata/tubesync.sqlite3 with TubeSync's own models, and records the
names TubeSync gave each file, so the Go tests can prove they match.

    docker run --rm -v "$PWD/scripts:/scripts:ro" -v "$PWD/testdata:/out" \
        --entrypoint python3 <tubesync image> /scripts/tubesync_fixture.py
'''
import json
import os
import shutil
import sys
import unicodedata
from datetime import datetime, timedelta, timezone

sys.path.insert(0, '/app')
os.environ.setdefault('DJANGO_SETTINGS_MODULE', 'tubesync.settings')
os.makedirs('/config/tasks', exist_ok=True)

import django
django.setup()

from django.core.management import call_command
call_command('migrate', verbosity=0)

from sync.models import Media, Source

TITLES = [
    'Sơn Tùng M-TP - Chúng Ta Của Tương Lai | OFFICIAL MV',
    'A & B + C: "quoted" <x> / y? 100% *live*',
    'Nấu ăn cho em (feat. PiaLinh) [Lyrics] 🎵',
    'Một bài hát có cái tên rất dài ' * 5,
    '___Under_score__ -- dash -- . , !',
    'ＦＵＬＬｗｉｄｔｈ　ｔｉｔｌｅ ½ ² ﬁ İstanbul',
    unicodedata.normalize('NFD', 'Đường về nhà là vào tim ta'),
    '夜に駆ける / 아이유 - 밤편지',
    'Tab\there\nnewline . trailing . ',
]

SOURCES = [
    ('PLfixtureOpus', 'Nhạc Trẻ & Remix_2024', 'nhac-tre', 'OPUS',
     '{yyyy_mm_dd}_{source}_{title}_{key}_{format}.{ext}'),
    ('PLfixtureM4a', 'Acoustic: "Chill" / 100%', 'acoustic', 'MP4A',
     '{yyyy}/{source_full} - {video_order} - {uploader} - {title_full} {title_full} [{key}].{ext}'),
]

expected = []
for number, (key, name, directory, acodec, template) in enumerate(SOURCES):
    if not hasattr(Media, 'download_finished'):
        # {video_order} is newer, and 0.13 does not shorten long names
        template = template.replace('{video_order} - ', '').replace(' {title_full} {title_full}', ' {title_full}')
    source = Source.objects.create(
        key=key, name=name, directory=directory, source_type='p', source_resolution='audio',
        source_acodec=acodec, media_format=template, index_schedule=86400,
        embed_metadata=False, embed_thumbnail=False, write_nfo=True,
    )
    for index, title in enumerate(TITLES):
        if not hasattr(Media, 'download_finished'):
            title = title[:80]  # 0.13 fails on file names over 255 bytes
        video = f's{number}song{index:05}'
        published = datetime(2023, 12, 25, tzinfo=timezone.utc) + timedelta(days=index * 3)
        media = Media.objects.create(
            source=source, key=video, title=title[:200], duration=200, published=published,
        )
        codec = 'opus' if acodec == 'OPUS' else 'mp4a.40.2'
        info = {
            'id': video, 'extractor_key': 'Youtube', 'title': title, 'uploader': f'Ca Sĩ: {index}',
            'upload_date': published.strftime('%Y%m%d'), 'description': 'Mô tả\ndòng hai',
            'categories': ['Music'], 'thumbnail': f'https://i.ytimg.com/vi/{video}/maxresdefault.jpg',
            'formats': [{
                'format_id': '251', 'format': '251 - audio only (medium)', 'format_note': 'medium',
                'ext': 'webm' if acodec == 'OPUS' else 'm4a', 'acodec': codec, 'vcodec': 'none',
                'abr': 130, 'tbr': 130, 'asr': 48000,
            }],
        }
        # as TubeSync's download_media_metadata task leaves it; newer versions
        # keep it in a table of its own, older ones (0.13) in a column
        if hasattr(media, 'ingest_metadata'):
            media.ingest_metadata(info)
            media.metadata = media.metadata_dumps(arg_dict={'_using_table': True})
        else:
            media.metadata = json.dumps(info)
        media.save()
        media = Media.objects.get(pk=media.pk)
        path = media.filepath
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(b'audio')
        if hasattr(media, 'download_finished'):
            media.download_finished('251', source.extension, path)
            media.save()
            media.rename_files()
        else:
            # what the download_media task of TubeSync 0.13 does
            media.media_file.name = str(source.type_directory_path / media.filename)
            media.downloaded = True
            media.download_date = datetime.now(timezone.utc)
            media.downloaded_format = 'audio'
            media.downloaded_audio_codec = codec
            media.save()
        media = Media.objects.get(pk=media.pk)
        assert os.path.exists(media.media_file.path), media.media_file.name
        expected.append({
            'source': name, 'codec': 'opus' if acodec == 'OPUS' else 'm4a', 'template': template,
            'folder': f'audio/{directory}', 'video': video, 'title': title[:200],
            'uploader': media.uploader, 'date': published.strftime('%Y%m%d'),
            'order': index + 1, 'file': media.media_file.name,
        })
    # never downloaded: skipped by hand, skipped by a filter, and still waiting
    for video, fields in (
        (f's{number}manual000', {'manual_skip': True, 'skip': True, 'published': datetime(2024, 3, 1, tzinfo=timezone.utc)}),
        (f's{number}filter000', {'skip': True, 'published': datetime(2024, 3, 2, tzinfo=timezone.utc)}),
        (f's{number}nodate000', {'skip': True}),
    ):
        media = Media.objects.create(source=source, key=video, title=video, duration=200)
        Media.objects.filter(pk=media.pk).update(**fields)

output = '/out/tubesync' if hasattr(Media, 'download_finished') else '/out/tubesync013'
shutil.copyfile('/config/db.sqlite3', output + '.sqlite3')
with open(output + '.json', 'w') as f:
    json.dump(expected, f, ensure_ascii=False, indent=1)
print(len(expected), 'files')
