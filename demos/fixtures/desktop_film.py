"""Puts what two screens showed beside each other for desktop-devices.py, with
what the laptop's microphone heard and its speaker played, all by one clock."""
from datetime import datetime
import json
from pathlib import Path
import re
import subprocess
import sys

from PIL import Image, ImageDraw, ImageFont

FONTS = ('/System/Library/Fonts/Helvetica.ttc', '/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf', '/usr/share/fonts/TTF/DejaVuSans.ttf')
BACK, TEXT, DIM, MIC, SPEAKER = '#14161c', '#f2f3f7', '#9aa0ae', '#7fd1ff', '#ffb86b'
MARGIN, TOP, BOTTOM = 24, 96, 92


def font(size):
    return ImageFont.truetype(next(f for f in FONTS if Path(f).exists()), size)


def began(out):
    """When the recordings in this folder began, by a line's two times."""
    line = json.loads((out / 'log.jsonl').read_text().splitlines()[0])
    stamp = re.sub(r'\.(\d+)', lambda m: '.' + (m[1] + '000000')[:6], line['at'].replace('Z', '+00:00'))
    return datetime.fromisoformat(stamp).timestamp() - line['ms'] / 1000


def film(folder, size, captions, end, target):
    """folder has Studio.mkv, Laptop.mkv and, for each time the conversation
    was opened, a folder of what its microphone and speaker did."""
    wide, tall = map(int, size.split('x'))
    width, height, begin = 2 * wide + 3 * MARGIN, tall + TOP + BOTTOM, captions[0][0]
    backdrop = Image.new('RGB', (width, height), BACK)
    canvas = ImageDraw.Draw(backdrop)
    for i, (name, what) in enumerate((('Studio', 'the computer with everything on it'), ('Laptop', 'another computer'))):
        left = MARGIN + i * (wide + MARGIN)
        canvas.text((left, TOP - 32), name, font=font(20), fill=TEXT)
        canvas.text((left + 80, TOP - 30), what, font=font(17), fill=DIM)
    for i, (name, colour) in enumerate((("Laptop's microphone", MIC), ("Laptop's speaker", SPEAKER))):
        canvas.text((MARGIN + i * (wide + MARGIN), height - 56), name, font=font(17), fill=colour)
    backdrop.save(folder / 'backdrop.png')

    inputs, graph = ['-loop', '1', '-framerate', '30', '-i', folder / 'backdrop.png'], []
    for i, name in enumerate(('Studio', 'Laptop')):
        inputs += ['-i', folder / f'{name}.mkv']
        graph.append(f'[{i + 1}:v]setpts=PTS-{begin:.6f}/TB,fps=30:start_time=0[v{i}]')
    graph += [f'[0:v][v0]overlay={MARGIN}:{TOP}[p0]', f'[p0][v1]overlay={2 * MARGIN + wide}:{TOP}[p1]']
    last, count = 'p1', 3
    for i, (at, words) in enumerate(captions):
        until = captions[i + 1][0] if i + 1 < len(captions) else end
        line = Image.new('RGBA', (width, 44), BACK)
        ImageDraw.Draw(line).text((MARGIN, 6), words, font=font(27), fill=TEXT)
        line.save(folder / f'caption{i}.png')
        inputs += ['-loop', '1', '-framerate', '30', '-i', folder / f'caption{i}.png']
        graph.append(f"[{last}][{count}:v]overlay=0:12:enable='between(t,{at - begin:.3f},{until - begin:.3f})'[c{i}]")
        last, count = f'c{i}', count + 1

    outs = sorted(folder.glob('out*'))
    for kind in ('mic', 'speaker'):
        heard = []
        for out in outs:
            if (out / f'{kind}.wav').exists():
                inputs += ['-i', out / f'{kind}.wav']
                graph.append(f'[{count}:a]aresample=48000,aformat=channel_layouts=mono,adelay={max(0, int((began(out) - begin) * 1000))}[{kind}{len(heard)}]')
                heard.append(f'[{kind}{len(heard)}]')
                count += 1
        graph.append(f'{"".join(heard)}amix=inputs={len(heard)}:normalize=0,apad,asplit[{kind}a][{kind}b]')
    for i, (kind, colour) in enumerate((('mic', MIC), ('speaker', SPEAKER))):
        graph.append(f'[{kind}b]volume=3,showwaves=s={wide - 200}x60:mode=cline:rate=30:scale=sqrt:draw=full:colors={colour.replace("#", "0x")}[{kind}w]')
        graph.append(f'[{last}][{kind}w]overlay={MARGIN + 200 + i * (wide + MARGIN)}:{height - 78}[w{i}]')
        last = f'w{i}'
    graph.append('[mica][speakera]amix=inputs=2:normalize=0,pan=stereo|c0=c0|c1=c0[a]')
    target = Path(target)
    target.parent.mkdir(exist_ok=True)
    subprocess.run(['ffmpeg', '-v', 'error', '-y', '-copyts', *map(str, inputs), '-filter_complex', ';'.join(graph), '-map', f'[{last}]', '-map', '[a]', '-t', f'{end - begin:.3f}',
                    '-c:v', 'libx264', '-crf', '20', '-pix_fmt', 'yuv420p', '-c:a', 'aac', '-b:a', '160k', '-movflags', '+faststart', str(target)], check=True)
    print(target, file=sys.stderr)
