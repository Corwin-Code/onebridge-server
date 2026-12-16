"""Install or verify the exact self-hosted Vue assets for the official console."""
import argparse
from pathlib import Path
from shutil import copyfile

HERE = Path(__file__).resolve().parent
DEST = HERE.parents[1] / 'frontend/public/site-assets'

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('site', type=Path, help='Built site directory')
    parser.add_argument('--write', action='store_true')
    args = parser.parse_args()
    source = args.site / 'site-assets'
    files = {f.relative_to(source) for folder in ('console','fonts') for f in (source/folder).rglob('*') if f.is_file() and f.name != '.DS_Store'}
    required = {'console/index.html','console/console.js','console/operator-models.js','console/utilities.css','console/chart.js','console/chart-LICENSE.txt','fonts/fonts.css'}
    if not required.issubset({p.as_posix() for p in files}):
        raise SystemExit('Incomplete built console')
    files.update(map(Path, ['window/brand.svg','window/lucide.js','window/lucide-LICENSE.txt']))
    for path in sorted(files):
        src, dst = source / path, DEST / path
        if args.write:
            dst.parent.mkdir(parents=True, exist_ok=True)
            copyfile(src, dst)
        if not dst.exists() or dst.read_bytes() != src.read_bytes():
            raise SystemExit(f'Console asset mismatch: {path}')
    if {p.relative_to(DEST) for p in DEST.rglob('*') if p.is_file() and p.name != '.DS_Store'} != files:
        raise SystemExit('Unrecognized files in the console bundle')
    print(f'PASS: {len(files)} self-hosted console assets match the public release')

if __name__ == '__main__':
    main()
