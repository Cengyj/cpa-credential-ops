#!/usr/bin/env python3
"""Prepare a verified source-only Docker context without copying runtime data."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
from release_support import source_candidates

ROOT = Path(__file__).resolve().parents[1]


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def prepare(destination, source=None, baseline_path=None):
    if destination.exists():
        raise ValueError('refusing to replace an existing build context')
    baseline_path = baseline_path or ROOT / 'host-patches/official-8.0.76-baseline.json'
    baseline = json.loads(baseline_path.read_text())
    source = source or ROOT / 'workspaces/CLIProxyAPI-official'
    for relative, expected in baseline['sha256'].items():
        if Path(relative).is_absolute() or '..' in Path(relative).parts:
            raise ValueError('unsafe source baseline path')
        path = source / relative
        if path.is_symlink() or not path.is_file() or digest(path) != expected:
            raise ValueError('official source baseline mismatch: ' + relative)
    destination.mkdir(parents=True)
    for relative in baseline['sha256']:
        target = destination / 'host' / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(source / relative, target)
    for directory in ('plugin', 'login-runtime-go'):
        for path in source_candidates(ROOT / directory, {'payload', '__pycache__', 'node_modules', '.git'}):
            relative = path.relative_to(ROOT)
            if path.is_symlink() or not path.is_file():
                continue
            if (path.suffix not in {'.go', '.mod', '.sum', '.json', '.js', '.css', '.html', '.py', '.md', '.txt'}
                    and path.name not in {'LICENSE', 'NOTICE'} and relative != Path('plugin/ui/logo.svg')):
                continue
            target = destination / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(path, target)
    for name, target in (('scripts/build_official_plugin.py', 'scripts/build_official_plugin.py'),
                         ('scripts/verify_standard_package.go', 'scripts/verify_standard_package.go'),
                         ('deploy/docker/build_plugin.py', 'build_plugin.py'),
                         ('deploy/docker/Dockerfile', 'Dockerfile')):
        (destination / target).parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / name, destination / target)
    host_build = {'version': baseline.get('build_version', '8.0.76'),
                  'source_baseline': baseline_path.name, 'baseline_sha256': digest(baseline_path),
                  'source_commit': baseline.get('git_commit'),
                  'provenance': baseline.get('provenance', 'recorded official source baseline')}
    (destination / 'host-build.json').write_text(json.dumps(host_build, indent=2) + '\n')
    manifest = {'unchanged_host_files': len(baseline['sha256']), 'host_baseline': baseline_path.name,
                'host_build': host_build,
                'source_sha256': {str(p.relative_to(destination)): digest(p) for p in sorted(destination.rglob('*')) if p.is_file()}}
    try:
        manifest['workspace_head'] = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, stderr=subprocess.DEVNULL, text=True).strip()
        manifest['workspace_status'] = subprocess.check_output(['git', 'status', '--short'], cwd=ROOT, stderr=subprocess.DEVNULL, text=True).splitlines()
    except subprocess.CalledProcessError:
        manifest['workspace_head'] = None
    (destination / 'build-inputs.json').write_text(json.dumps(manifest, indent=2) + '\n')
    (destination.parent / (destination.name + '-manifest.json')).write_text(json.dumps(manifest, indent=2) + '\n')
    print(destination)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('destination', type=Path)
    parser.add_argument('--host-source', type=Path)
    parser.add_argument('--host-baseline', type=Path)
    args = parser.parse_args()
    if bool(args.host_source) != bool(args.host_baseline):
        parser.error('--host-source and --host-baseline must be supplied together')
    prepare(args.destination.resolve(), args.host_source, args.host_baseline)
