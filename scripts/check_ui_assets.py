#!/usr/bin/env python3
"""Keep both native editions and the public asset allowlist in lockstep."""
import argparse
import json
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
UI = ROOT / 'plugin/ui'


def check(write=False, node=None):
    names = json.loads((UI / 'public_assets.json').read_text())
    if len(names) != len(set(names)) or not {'index.html', 'login.js', 'theme.js', 'app.js', 'style.css', 'logo.svg'} <= set(names):
        raise ValueError('invalid public asset manifest')
    types = {'.js': 'application/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml'}
    for name in names:
        path = UI / name
        if not re.fullmatch(r'(?:[a-z0-9-]+\.(?:html|js|css)|logo\.svg)', name) or path.is_symlink() or not path.is_file():
            raise ValueError(f'invalid public asset {name}')
    overrides = sorted(p.name for p in (UI / 'host_oauth').glob('*.js'))
    if set(overrides) != {'login.js', 'account-view.js'}:
        raise ValueError('host OAuth overlays are incomplete')
    for name in names + ['host_oauth/' + name for name in overrides]:
        path = UI / name
        if path.suffix == '.js' and node:
            subprocess.run([node, '--check', str(path)], check=True)
        if name == 'theme.js':
            for asset in re.findall(r"""['"]([a-z0-9-]+\.(?:js|css))['"]""", path.read_text()):
                if asset not in names:
                    raise ValueError(f'{name}: missing route asset {asset}')
        if path.suffix in {'.js', '.html'}:
            for asset in re.findall(r"""(?:from\s+|import\(\s*|(?:href|src)=)['"]\./([^'"]+)['"]""", path.read_text()):
                if asset not in names:
                    raise ValueError(f'{name}: missing dependency {asset}')
    if {p.name for p in UI.iterdir() if p.suffix in types} != set(names):
        raise ValueError('public UI files differ from manifest')
    for edition in ['embed.go', 'embed_host_oauth.go']:
        files = list(names)
        if edition == 'embed_host_oauth.go':
            files = [name for name in files if name not in overrides]
            files += ['host_oauth/accounts.html'] + ['host_oauth/' + name for name in overrides]
        update(UI / edition, r'//go:embed [^\n]+', '//go:embed ' + ' '.join(files), write)
    rows = ''.join('\t{"%s", "%s; charset=utf-8"},\n' % (name, types[Path(name).suffix]) for name in names)
    update(ROOT / 'plugin/cmd/credential-ops/main.go', r'(?<=var staticResources = \[\]struct\{ name, contentType string \}\{\n)[^\n]*(?:\n\t[^\n]*)*\n(?=\})', rows, write)


def update(path, pattern, replacement, write):
    text = path.read_text()
    updated, count = re.subn(pattern, lambda match: replacement, text)
    if count != 1:
        raise ValueError(f'expected exactly one resource list in {path}')
    if updated != text:
        if not write:
            raise ValueError(f'{path.name} differs from public_assets.json. Run scripts/check_ui_assets.py --write')
        path.write_text(updated)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--write', action='store_true')
    parser.add_argument('--node')
    args = parser.parse_args()
    check(args.write, args.node)
