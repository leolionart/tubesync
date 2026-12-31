"""Read and fill the tags of an audio file.

tag.py info FILE               -> {"cover": bool, "tags": bool}
tag.py fill FILE IMAGE JSON    -> {"changed": bool}

Only what is missing is added. IMAGE may be empty.
"""

import base64
import json
import sys

import mutagen
from mutagen.flac import Picture
from mutagen.id3 import APIC, COMM, TCON, TDRC, TIT2, TPE1, TXXX
from mutagen.mp3 import MP3
from mutagen.mp4 import MP4, MP4Cover
from mutagen.oggopus import OggOpus
from mutagen.oggvorbis import OggVorbis

MP4_KEYS = {
    'title': '\xa9nam', 'artist': '\xa9ART', 'date': '\xa9day', 'comment': '\xa9cmt',
    'description': 'desc', 'genre': '\xa9gen',
}
ID3_FRAMES = {'title': TIT2, 'artist': TPE1, 'date': TDRC, 'comment': COMM, 'genre': TCON, 'description': TXXX}


def open_file(path):
    audio = mutagen.File(path)
    if not isinstance(audio, (MP4, MP3, OggOpus, OggVorbis)):
        sys.exit(f'unsupported file type: {type(audio).__name__}')
    if audio.tags is None:
        audio.add_tags()
    return audio


def has_cover(audio):
    if isinstance(audio, MP4):
        return bool(audio.tags.get('covr'))
    if isinstance(audio, MP3):
        return bool(audio.tags.getall('APIC'))
    return bool(audio.tags.get('metadata_block_picture'))


def has_tags(audio):
    if isinstance(audio, MP4):
        return bool(audio.tags.get('\xa9nam'))
    if isinstance(audio, MP3):
        return bool(audio.tags.getall('TIT2'))
    return bool(audio.tags.get('title'))


def add_cover(audio, data):
    if isinstance(audio, MP4):
        audio.tags['covr'] = [MP4Cover(data, imageformat=MP4Cover.FORMAT_JPEG)]
    elif isinstance(audio, MP3):
        audio.tags.add(APIC(encoding=3, mime='image/jpeg', type=3, desc='Cover', data=data))
    else:
        picture = Picture()
        picture.type, picture.mime, picture.data = 3, 'image/jpeg', data
        audio.tags['metadata_block_picture'] = [base64.b64encode(picture.write()).decode('ascii')]


def add_tag(audio, name, value):
    if isinstance(audio, MP4):
        if not audio.tags.get(MP4_KEYS[name]):
            audio.tags[MP4_KEYS[name]] = [value]
            return True
    elif isinstance(audio, MP3):
        frame = ID3_FRAMES[name]
        if not audio.tags.getall(frame.__name__):
            extra = {COMM: {'lang': 'eng', 'desc': ''}, TXXX: {'desc': 'description'}}.get(frame, {})
            audio.tags.add(frame(encoding=3, text=[value], **extra))
            return True
    elif not audio.tags.get(name):
        audio.tags[name] = [value]
        return True
    return False


def main():
    action, path = sys.argv[1], sys.argv[2]
    audio = open_file(path)
    if 'info' == action:
        print(json.dumps({'cover': has_cover(audio), 'tags': has_tags(audio)}))
        return
    image, tags = sys.argv[3], json.loads(sys.argv[4])
    changed = False
    if image and not has_cover(audio):
        with open(image, 'rb') as handle:
            add_cover(audio, handle.read())
        changed = True
    for name, value in tags.items():
        if value and name in MP4_KEYS:
            changed = add_tag(audio, name, value) or changed
    if changed:
        audio.save()
    print(json.dumps({'changed': changed}))


main()
