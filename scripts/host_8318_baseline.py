"""Resolve the recorded 8318 host without pulling or changing containers."""
import hashlib
import json
from pathlib import Path
import re
from release_support import require_plugin_identity


BASELINE_PATH = Path(__file__).resolve().parents[1] / 'host-patches/current-8318-source-baseline.json'


def load_baseline(path=BASELINE_PATH):
    raw = path.read_bytes()
    baseline = json.loads(raw)
    image = baseline.get('image', '')
    if not isinstance(image, str) or not re.fullmatch(r'[^\s@]+@sha256:[0-9a-f]{64}', image):
        raise ValueError('8318 baseline must pin a full repository image digest')
    if baseline.get('image_arch') != 'linux/amd64':
        raise ValueError('8318 baseline must specify linux/amd64')
    version, commit = baseline.get('build_version'), baseline.get('git_commit')
    if not isinstance(version, str) or not version.strip():
        raise ValueError('8318 baseline build version is missing')
    if not isinstance(commit, str) or not re.fullmatch(r'[0-9a-f]{40}', commit):
        raise ValueError('8318 baseline source commit is missing or invalid')
    return {'image': image, 'image_arch': baseline['image_arch'], 'host_version': version,
            'source_commit': commit, 'source_baseline': path.name,
            'baseline_sha256': hashlib.sha256(raw).hexdigest()}


def verify_package(manifest, baseline):
    require_plugin_identity(manifest)
    if not (manifest.get('embedded_login_runtime') is True and manifest.get('release_build') is True and
            manifest.get('arch') == 'amd64' and manifest.get('platform') == 'linux'):
        raise ValueError('expected the complete Linux amd64 package')
    source = manifest.get('host_source')
    if not isinstance(source, dict) or manifest.get('host_version') != baseline['host_version'] or any(
            source.get(key) != baseline[key] for key in ('source_commit', 'source_baseline', 'baseline_sha256')):
        raise ValueError('package was not built from the current 8318 source baseline')


def inspect_image(baseline, docker):
    # A repository digest and a Docker image ID identify different objects.
    images = json.loads(docker('image', 'inspect', baseline['image']))
    if not isinstance(images, list) or len(images) != 1 or not isinstance(images[0], dict):
        raise ValueError('could not resolve the pinned 8318 image')
    image = images[0]
    if baseline['image'] not in (image.get('RepoDigests') or []):
        raise ValueError('Docker image does not contain the pinned 8318 repository digest')
    if f"{image.get('Os')}/{image.get('Architecture')}" != baseline['image_arch']:
        raise ValueError('pinned 8318 image architecture differs from the source baseline')
    image_id = image.get('Id', '')
    if not isinstance(image_id, str) or not re.fullmatch(r'sha256:[0-9a-f]{64}', image_id):
        raise ValueError('pinned 8318 image ID is missing or invalid')
    return image_id


def inspect_running_container(baseline, name, docker):
    image_id = inspect_image(baseline, docker)
    containers = json.loads(docker('inspect', name))
    if not isinstance(containers, list) or len(containers) != 1 or not isinstance(containers[0], dict):
        raise ValueError('could not inspect the authorized 8318 container')
    current = containers[0]
    if current.get('Image') != image_id or current.get('State', {}).get('Running') is not True:
        raise ValueError('authorized CPA image or process changed')
    return current, image_id
