"""Verify connection failures and cold-store recovery on a new offline 8318 fixture."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time
import uuid

from host_8318_baseline import inspect_image, load_baseline, verify_package
from smoke_ui_package import CURL, PREFIX


def docker(*args, data=None):
    return subprocess.run(['docker', *args], input=data, check=True, capture_output=True, timeout=45).stdout


def until(read, accept, description, seconds=30):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = read()
            if accept(value):
                return value
        except subprocess.CalledProcessError:
            pass
        time.sleep(.15)
    raise AssertionError('Timed out waiting for ' + description)


def check(package, output):
    baseline = load_baseline()
    manifest = json.loads((package / 'build-manifest.json').read_text())
    verify_package(manifest, baseline)
    image = inspect_image(baseline, docker)
    library = package / 'credential-ops.so'
    digest = hashlib.sha256(library.read_bytes()).hexdigest()
    assert digest == manifest['checksums']['credential-ops.so']
    name = 'mq-fault-' + uuid.uuid4().hex[:12]
    client = name + '-client'
    checks = []
    key = secrets.token_urlsafe(32)
    with tempfile.TemporaryDirectory(prefix=name) as temporary:
        root = Path(temporary)
        for directory in ('auths', 'plugins', 'data'):
            (root / directory).mkdir()
        shutil.copyfile(library, root / 'plugins/credential-ops.so')
        config = {'config-version': 8,
                  'server': {'host': '127.0.0.1', 'port': 18379, 'discovery': {'enabled': False},
                             'kv-store': {'path': '/probe/kv.db'}},
                  'management': {'secret-key': key, 'disable-control-panel': True, 'disable-auto-update-panel': True},
                  'oauth': {'auth-dir': '/probe/auths'}, 'plugins': {'enabled': True, 'dir': '/probe/plugins',
                      'configs': {'credential-ops': {'enabled': True, 'data_dir': '/probe/data', 'scheduling_enabled': False}}}}
        (root / 'config.yaml').write_text(json.dumps(config))
        mount = 'type=bind,source=' + str(root) + ',target=/probe'
        owner = str(os.getuid()) + ':' + str(os.getgid())
        relay = root / 'relay.py'
        relay.write_text("""from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from pathlib import Path
import time
class Health(BaseHTTPRequestHandler):
    def log_message(self, *args): pass
    def do_GET(self):
        if self.path != '/v8/management/observability/requests/in-flight':
            self.send_error(404)
            return
        mode = Path('/probe/mode').read_text().strip()
        with open('/probe/probes', 'a') as log:
            print(mode, file=log)
        if mode == 'timeout':
            time.sleep(6)
            return
        if mode == 'pass':
            upstream = HTTPConnection('127.0.0.1', 18379, timeout=5)
            try:
                upstream.request('GET', self.path, headers={'Authorization': self.headers.get('Authorization', '')})
                response = upstream.getresponse()
                status, body = response.status, response.read()
            finally:
                upstream.close()
        else:
            status, body = int(mode), b'{}'
        self.send_response(status)
        if status in (429, 503): self.send_header('Retry-After', '4')
        self.send_header('Content-Type','application/json')
        self.send_header('Content-Length',str(len(body)))
        self.end_headers()
        self.wfile.write(body)
ThreadingHTTPServer(('127.0.0.1',18380),Health).serve_forever()
""")
        mode = root / 'mode'
        mode.write_text('pass')
        record = root / 'data/management/connection.json'
        probes = root / 'probes'
        state_path = PREFIX + '/connection'

        def request(path, method='GET', payload=None, access=key):
            args = ['exec', '-i', client, 'curl', '-sS', '--noproxy', '*', '--max-time', '4',
                    '-w', '\\n%{http_code}', '-X', method, '--header', '@-']
            if payload is not None:
                args.extend(['--header', 'Content-Type: application/json', '--data-binary', json.dumps(payload)])
            raw = docker(*args, 'http://127.0.0.1:18379' + path, data=('Authorization: Bearer ' + access + '\n').encode())
            body, status = raw.rsplit(b'\n', 1)
            try:
                value = json.loads(body)
            except ValueError:
                value = None
            return int(status), value

        def state():
            return request(state_path)

        def await_state(expected, seconds=30):
            return until(state, lambda item: item[0] == 200 and item[1]['state'] == expected, expected, seconds)[1]

        def boot():
            docker('run', '-d', '--name', name, '--network', 'container:' + client, '--platform', 'linux/amd64',
                   '--pull=never', '--mount', mount, '--user', owner, '-e', 'CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:18380',
                   image, './CLIProxyAPI', '--config', '/probe/config.yaml', '--standalone', '--local-model')

        def replace():
            docker('kill', name)
            docker('rm', name)
            boot()

        docker('run', '-d', '--name', client, '--network', 'none', '--pull=never', '--mount', mount,
               '--user', owner, CURL, 'python3', '-u', '/probe/relay.py')
        try:
            boot()
            first = await_state('unconfigured')
            assert request(state_path, access='incorrect-synthetic-key')[0] == 401
            for _ in range(8):
                assert state() == (200, first)
            assert not probes.exists() and not record.exists()
            checks.append({'case': 'incorrect then corrected management API access, authenticated status reads',
                           'wrong_http': 401, 'successful_reads': 8, 'loopback_probes': 0, 'key_installed': False})
            setup = {'revision': first['revision'], 'mode': 'configure'}
            mode.write_text('503')
            failure, _ = request(state_path, 'PUT', setup)
            assert failure >= 400 and not record.exists()
            mode.write_text('pass')
            ok, saved = request(state_path, 'PUT', setup)
            assert ok == 200 and saved['state'] == 'ready' and record.exists()
            assert request(state_path, 'DELETE', {'revision': first['revision']})[0] == 409
            checks.append({'case': 'failed loopback verification then recovery and stale configuration revision',
                           'verify_failure_http': failure, 'configure_http': ok, 'stale_clear_http': 409})

            status, rule = request(PREFIX + '/rules', 'POST', {'name': name, 'target_scope': 'all_enabled',
                                   'models': ['offline'], 'question_id': 'logic-boxes', 'enabled': False,
                                   'idempotency_key': name + '-create'})
            assert status == 200 and not rule['enabled']

            for denial, label in [('429', 'rate_limited'), ('403', 'restricted'), ('503', 'waiting'), ('timeout', 'waiting')]:
                mode.write_text(denial)
                replace()
                limited = until(state, lambda s: s[0] == 200 and s[1]['state'] == label and s[1].get('next_attempt_at'), label)[1]
                assert limited['configured'] and limited['source'] == 'saved'
                count_before = len(probes.read_text().splitlines())
                for _ in range(3):
                    assert state()[0] == 200
                assert len(probes.read_text().splitlines()) == count_before
                mode.write_text('pass')
                restored = await_state('ready', 75 if denial == '403' else 30)
                assert restored['revision'] == saved['revision']
                checks.append({'case': 'same-volume process replacement and transient loopback denial',
                               'injected_http': int(denial) if denial.isdigit() else None, 'injected_fault': denial,
                               'observed_state': label, 'observation_reads': 3,
                               'extra_probes_on_reads': 0, 'restored_without_put': True})

            mode.write_text('401')
            replace()
            invalid = await_state('invalid')
            assert 'key' not in json.loads(record.read_text())
            mode.write_text('pass')
            status, corrected = request(state_path, 'PUT', {'revision': invalid['revision'], 'mode': 'configure'})
            assert status == 200 and corrected['state'] == 'ready'
            status, cleared = request(state_path, 'DELETE', {'revision': corrected['revision']})
            assert status == 200 and not cleared['configured']
            replace()
            assert not await_state('unconfigured')['configured']
            assert 'key' not in json.loads(record.read_text())
            status, rules = request(PREFIX + '/rules')
            assert status == 200 and [r['id'] for r in rules['items']] == [rule['id']]
            checks.append({'case': 'backend 401, explicit repair and clear, reopen on original volume',
                           'invalidated_key_removed': True, 'original_rule_preserved': True})
            delete = name + '-delete'
            status, _ = request(PREFIX + '/rules', 'DELETE', {'id': rule['id'], 'revision': rule['revision'], 'idempotency_key': delete})
            assert status == 202
            until(lambda: request(PREFIX + '/rules/commands?idempotency_key=' + delete),
                  lambda r: r[0] == 200 and r[1]['state'] == 'completed', 'rule cleanup')
            assert not request(PREFIX + '/rules')[1]['items']

            # Operate on stopped disposable storage. The saved file is the exact fixture checkpoint.
            docker('stop', name)
            account_db = root / 'data/accounts/credential-login.db'
            original = account_db.read_bytes()
            account_db.write_bytes(b'')
            docker('start', name)
            until(lambda: request('/v8/management/plugins'),
                  lambda r: r[0] == 200 and any(
                      entry['id'] == 'credential-ops' and entry['configured'] and not entry['registered']
                      for entry in r[1]['plugins']), 'configured plugin refused registration')
            failures = [request(PREFIX + '/login/accounts')[0] for _ in range(5)]
            assert failures == [404] * 5
            assert not account_db.read_bytes()
            docker('stop', name)
            account_db.write_bytes(original)
            docker('start', name)
            assert await_state('unconfigured')['revision'] == cleared['revision']
            assert request(PREFIX + '/login/accounts') == (200, {'items': []})
            checks.append({'case': 'zero-length account DB on stopped fixture and exact checkpoint restore',
                           'unavailable_http': failures, 'registered_with_damaged_store': False,
                           'damaged_bytes_preserved': True, 'recovered': True})
            # The lockout test is last; allow the isolated CPA to enforce its
            # real policy on this client. No live management port is published.
            denied = []
            for _ in range(16):
                status, _ = request(state_path, access='incorrect-synthetic-key')
                denied.append(status)
                if status == 403:
                    break
            assert denied[0] == 401 and denied[-1] == 403
            assert state()[0] == 403
            checks.append({'case': 'repeated invalid management API authentication on isolated CPA',
                           'failed_responses': denied, 'correct_key_during_ban_http': 403})
        finally:
            for target in (name, client):
                subprocess.run(['docker', 'rm', '-f', target], capture_output=True, check=False)
            names = docker('ps', '-a', '--format', '{{.Names}}').decode().splitlines()
            assert name not in names and client not in names
    assert not root.exists()
    output.write_text(json.dumps({'run_id': name, 'image': image, 'sha256': digest, 'network': 'none',
        'plugin': manifest['plugin_version'], 'checks': checks, 'containers_removed': True, 'temporary_volume_removed': True}, indent=2) + '\n')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('package', type=Path)
    parser.add_argument('output', type=Path)
    args = parser.parse_args()
    check(args.package.resolve(), args.output.resolve())
