"""Exercise credential policies on an unchanged, network-isolated CPA with fake credentials."""
import argparse
from collections import Counter
from contextlib import ExitStack
import hashlib
import json
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
import uuid
import zipfile
from pathlib import Path
from urllib.parse import quote

from host_8318_baseline import inspect_image, load_baseline, verify_package
from smoke_rule_deletion import delete_rule, rule_inventory, wait_deletion
from smoke_scope_skips import CATALOG_EXCLUDED_MODEL, verify_scope_skips

HOST = 'cliproxyapi:8.0.76-local'
CURL = 'golang:1.26-bookworm'
PREFIX = '/v0/management/plugins/credential-ops'


def docker(*args, **kwargs):
    return subprocess.run(['docker', *args], check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, **kwargs).stdout


def main(package, output, interrupt_status=False, upstream_errors=False, scope_skips=False, error_suspensions=False, credential_replacements=False, runtime_policy=False, manual_readmission=False, scheduled_addition=False, rule_history_clear=False, quality_operations=False, delete_during_write=False, policy_transition=False, queued_interruption=False, browser_delete=False):
    delete_during_write = delete_during_write or browser_delete
    interrupt_status = interrupt_status or delete_during_write
    manifest = json.loads((package / 'build-manifest.json').read_text())
    official_baseline = Path(__file__).resolve().parents[1] / 'host-patches/official-8.0.76-baseline.json'
    official_package = manifest.get('host_source', {}).get('baseline_sha256') == hashlib.sha256(official_baseline.read_bytes()).hexdigest()
    if official_package and manifest.get('arch') in ('amd64', 'arm64') and manifest.get('host_version') == '8.0.76':
        host, host_label, platform = HOST, 'unchanged official 8.0.76', 'linux/' + manifest['arch']
    elif manifest.get('arch') == 'amd64':
        baseline = load_baseline()
        verify_package(manifest, baseline)
        inspect_image(baseline, docker)
        host = baseline['image']
        host_label = baseline['host_version']
        platform = baseline['image_arch']
    else:
        host, host_label, platform = HOST, 'unchanged official 8.0.76', 'linux/arm64'
        if manifest.get('arch') != 'arm64' or not manifest.get('host_version', '').startswith('8.0.76'):
            raise ValueError('unrecognized synthetic host/package combination')
    archive = package / f'credential-ops_{manifest["plugin_version"]}_linux_{manifest["arch"]}.zip'
    assert hashlib.sha256(archive.read_bytes()).hexdigest() == manifest['checksums'][archive.name]
    name = 'mq-policy-check-' + uuid.uuid4().hex[:10]
    mock = name + '-upstream'
    key = secrets.token_urlsafe(32)
    business_key = secrets.token_urlsafe(32)
    created_rules, created_runs, batch_ids = set(), set(), set()
    observed_credentials = set()
    request_counts = Counter()
    host_starts = 1

    def record_items(route, verb, data):
        if not isinstance(data, dict):
            return
        if route == PREFIX + '/rules' and verb == 'POST' and data.get('id'):
            created_rules.add(data['id'])
        if route == PREFIX + '/runs':
            if data.get('run_id'):
                created_runs.add(data['run_id'])
            for row in data.get('items', []):
                if row.get('id'):
                    created_runs.add(row['id'])
        if route == PREFIX + '/runs/detail' and data.get('id'):
            created_runs.add(data['id'])
        result = data.get('result') or data
        if isinstance(result, dict) and result.get('scope_batch_id'):
            batch_ids.add(result['scope_batch_id'])

    def request(path, body=None, method=None, allowed=(200, 202), *, discard_reply=False):
        route = path.split('?', 1)[0]
        verb = method or ('GET' if body is None else 'POST')
        request_counts[verb + ' ' + route] += 1
        if discard_reply:
            # The client observes acceptance headers and closes the connection
            # before reading the receipt. Recovery has only its original key.
            script = ("import http.client,json,sys; p,m,b,k=json.load(sys.stdin); "
                      "c=http.client.HTTPConnection('127.0.0.1',18379,timeout=10); "
                      "c.request(m,p,json.dumps(b),{'Authorization':'Bearer '+k,'Content-Type':'application/json'}); "
                      "print(c.getresponse().status); c.close()")
            status = int(docker('exec', '-i', mock, 'python3', '-c', script,
                                input=json.dumps([path, method or 'POST', body, key]).encode()))
            assert status in allowed, (path, status)
            return
        args = ['exec', '-i', mock, 'curl', '-qsS', '--noproxy', '*', '--max-time', '10', '-w', '\n%{http_code}', '--header', '@-']
        if body is not None:
            args += ['--header', 'Content-Type: application/json', '--data-binary', json.dumps(body)]
        if method:
            args += ['-X', method]
        bearer = business_key if path.startswith('/v1/') else key
        raw = docker(*args, 'http://127.0.0.1:18379' + path, input=f'Authorization: Bearer {bearer}\n'.encode())
        raw, status = raw.rsplit(b'\n', 1)
        data = json.loads(raw)
        assert int(status) in allowed, (path, status, data)
        record_items(route, verb, data)
        if route == '/v8/management/credentials' and verb == 'POST' and '?name=' in path:
            observed_credentials.add(path.partition('?name=')[2])
        return data

    def rule(action, restore=False, scope='all_enabled'):
        return request(PREFIX + '/rules', {'name': 'isolated policy check', 'object_types': ['oauth'], 'target_scope': scope, 'models': models, 'samples': 2, 'question_id': 'logic-boxes', 'judge': {'mode': 'deterministic'}, 'parameters': {'max_tokens': 128, 'reasoning_effort': 'high'}, 'action': action, 'auto_restore': restore, 'enabled': True, 'activation': 'keep'})

    def recorded_calls():
        path = root / 'calls.jsonl'
        return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []

    previous_mutations = []

    def mutation_log():
        log = subprocess.run(['docker', 'logs', name], check=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout.decode()
        return previous_mutations + re.findall(r'\|\s*(PATCH|DELETE)\s+"(/v8/management/credentials(?:/status|\?[^"]*))"', log)

    measured = []

    def run(rule, outcomes=('4', '4', '4', '4'), write=None, target='one.json'):
        calls_before = len(recorded_calls())
        writes_before = len(mutation_log())
        preview = request(PREFIX + '/rules/scope-preview', rule)
        assert preview['verified'] and preview['candidates']['provider'] == 0
        assert len(recorded_calls()) == calls_before and len(mutation_log()) == writes_before
        (root / 'round.json').write_text(json.dumps({'start': calls_before, 'outcomes': outcomes}))
        receipt = request(PREFIX + '/rules/run', {'id': rule['id'], 'revision': rule['revision']})
        for field in ('candidates','count','skipped','recovery_count'):
            assert receipt[field] == preview[field], (field, preview, receipt)
        rows = []
        if receipt['count']:
            until = time.monotonic() + 25
            while time.monotonic() < until:
                all_rows = request(PREFIX + '/runs?scope_batch_id=' + receipt['scope_batch_id'])['items']
                assert len(all_rows) == receipt['count'] + receipt['skipped']
                if all(r['status'] not in ('queued', 'running') and not r['action_status'].endswith('_pending') for r in all_rows):
                    rows = [r for r in all_rows if not r.get('preflight_detail') and r['status'] != 'skipped']
                    break
                time.sleep(.1)
            else:
                raise AssertionError('Synthetic rule did not finish')
        writes = mutation_log()[writes_before:]
        expected = []
        if write in ('disable', 'enable'):
            expected = [('PATCH', '/v8/management/credentials/status')]
        elif write == 'delete':
            expected = [('DELETE', '/v8/management/credentials?name=' + target)]
        assert writes == expected, (outcomes, writes, expected, [(r.get('action_status'), r.get('block_reason'), [(s.get('execution_status'), s.get('quality_verdict'), s.get('error')) for s in r.get('samples', [])]) for r in rows], receipt)
        file = root / 'auths' / target
        disabled = bool(json.loads(file.read_text()).get('disabled')) if file.exists() else None
        if write:
            assert disabled is {'disable': True, 'enable': False, 'delete': None}[write], (write, target, disabled)
        probes = recorded_calls()[calls_before:]
        if rows:
            assert len(rows) == 1 and [c['outcome'] for c in probes] == list(outcomes), (
                probes, [(r['status'], r.get('error'), [s.get('error') for s in r.get('samples', [])]) for r in rows])
            assert [s['model'] for s in rows[0]['samples']] == ([models[0]] * 2 + [models[1]] * 2)[:len(outcomes)]
            for probe, sample in zip(probes, rows[0]['samples']):
                probe.update(index=sample['index'], plugin_output=sample.get('output'), verdict=sample['quality_verdict'],
                             execution_status=sample['execution_status'], reason=sample.get('reason') or sample.get('error'))
        else:
            assert not probes, probes
        measured.append({'policy': rule['action'], 'scope': rule['target_scope'], 'file': target,
                         'action_status': rows[0]['action_status'] if rows else 'skipped',
                         'candidates': receipt['candidates'], 'recovery_count': receipt['recovery_count'],
                         'samples': probes, 'cpa_writes': writes, 'file_exists_after': file.exists(),
                         'file_disabled_after': disabled})
        return rows

    with tempfile.TemporaryDirectory(prefix='mq-policy-offline-') as tmp, ExitStack() as processes:
        root = Path(tmp)
        for directory in ['auths', 'plugins', 'data']:
            (root / directory).mkdir()
        with zipfile.ZipFile(archive) as z:
            library = z.read('credential-ops.so')
            assert hashlib.sha256(library).hexdigest() == manifest['checksums']['credential-ops.so']
            (root / 'plugins/credential-ops.so').write_bytes(library)
        def credential(name):
            return {'type': 'codex', 'access_token': 'offline-only-' + name, 'account_id': 'synthetic-' + name, 'email': name + '@example.test', 'base_url': 'http://127.0.0.1:18887/v1'}
        if queued_interruption:
            credentials = {account: credential(account) for account in ('one', 'two')}
        elif credential_replacements or runtime_policy or manual_readmission or scheduled_addition or quality_operations or policy_transition:
            credentials = {'one': credential('one')}
        elif error_suspensions or rule_history_clear:
            from smoke_error_suspensions import ACCOUNTS
            credentials = {account: {**credential(account), 'plan_type': 'plus'} for account in ACCOUNTS}
            credentials['catalog']['excluded_models'] = [CATALOG_EXCLUDED_MODEL]
        elif upstream_errors:
            from smoke_upstream_errors import INITIAL_ACCOUNTS, verify
            credentials = {account: credential(account) for account in INITIAL_ACCOUNTS}
        else:
            credentials = {'one': credential('one'), 'native': {
                **credential('native'), 'type': 'kimi', 'proxy_url': 'direct', 'expired': '2099-01-01T00:00:00Z',
            }}
            if scope_skips:
                credentials = {'operator': {**credential('operator'), 'disabled': True},
                               'missing-model': {**credential('missing-model'), 'plan_type': 'free', 'excluded_models': [CATALOG_EXCLUDED_MODEL]},
                               'native': credentials['native'],
                               'native-disabled': {**credentials['native'], **credential('native-disabled'), 'type': 'kimi', 'disabled': True}}
        observed_credentials.update(account + '.json' for account in credentials)
        for account, data in credentials.items():
            (root / 'auths' / (account + '.json')).write_text(json.dumps(data))
        config = {'config-version': 8, 'server': {'host': '127.0.0.1', 'port': 18379, 'discovery': {'enabled': False}, 'kv-store': {'path': '/probe/kv.db'}}, 'management': {'secret-key': key, 'disable-control-panel': True, 'disable-auto-update-panel': True}, 'oauth': {'auth-dir': '/probe/auths'}, 'plugins': {'enabled': True, 'dir': '/probe/plugins', 'configs': {'credential-ops': {'enabled': True, 'data_dir': '/probe/data', 'scheduling_enabled': False}}}}
        if manual_readmission:
            # The second explicit test crosses a retired limit supplied by an older host config.
            config['plugins']['configs']['credential-ops'].update(daily_calls=1, max_samples=1)
        if queued_interruption:
            config['plugins']['configs']['credential-ops']['workers'] = 1
        native_codex = runtime_policy or manual_readmission or quality_operations or queued_interruption
        if native_codex:
            config['access'] = {'api-keys': [business_key]}
            subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
                            '-subj', '/CN=chatgpt.com', '-addext', 'subjectAltName=DNS:chatgpt.com',
                            '-keyout', str(root / 'fixture-key.pem'), '-out', str(root / 'fixture-cert.pem')],
                           check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        (root / 'config.yaml').write_text(json.dumps(config))
        shutil.copyfile(Path(__file__).with_name('fixtures') / 'credential_policy_upstream.py', root / 'fake.py')
        record_writes = upstream_errors or error_suspensions or credential_replacements or native_codex or scheduled_addition or rule_history_clear or policy_transition
        adapter_port = 18479 if interrupt_status or record_writes else 18379
        business_fixture = ['--add-host', 'chatgpt.com:127.0.0.1', '-e', 'SSL_CERT_FILE=/probe/fixture-cert.pem'] if native_codex else []
        def start_host():
            docker('run', '-d', '--platform', platform, '--pull=never', '--network', 'none', '--name', name, *business_fixture, '-e', f'CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:{adapter_port}', '--mount', f'type=bind,source={root},target=/probe', host, './CLIProxyAPI', '--config', '/probe/config.yaml', '--standalone', '--local-model')

        start_host()
        try:
            def start_fixture():
                fixture_args = ['--record-writes'] if record_writes else []
                if native_codex:
                    fixture_args.append('--business-tls')
                docker('run', '-d', '--pull=never', '--name', mock, '--network', 'container:' + name, '--mount', f'type=bind,source={root},target=/probe', CURL, 'python3', '-u', '/probe/fake.py', *fixture_args)

            def restart_with_fixture(recreate_after=None, *, await_management=False, kill=False):
                nonlocal host_starts
                host_starts += 1
                if kill:
                    docker('kill', name)
                    (root / 'hold-policy.json').unlink(missing_ok=True)
                docker('rm', '-f', mock)
                if kill:
                    docker('start', name)
                elif recreate_after is None:
                    docker('restart', name)
                else:
                    docker('stop', name)
                    old_mutations = mutation_log()
                    previous_mutations[:] = old_mutations
                    docker('rm', name)
                    time.sleep(max(0, recreate_after - time.time()))
                    start_host()
                start_fixture()
                if await_management:
                    # The plugin can serve local queries while its verifier is
                    # waiting for the restarted loopback relay. Observe the
                    # saved revision before issuing a management-dependent command.
                    deadline = time.monotonic() + 30
                    states = []
                    status = {}
                    while time.monotonic() < deadline:
                        try:
                            status = request(PREFIX + '/connection')
                        except (subprocess.CalledProcessError, ValueError):
                            time.sleep(.2)
                            continue
                        state = status.get('state')
                        if not states or states[-1] != state:
                            states.append(state)
                        if state == 'ready':
                            assert status['source'] == 'saved' and status['revision'] == configured['revision']
                            return states
                        if state not in ('waiting', 'rate_limited', 'restricted'):
                            raise AssertionError(('persisted management authorization did not load', state, status.get('code')))
                        time.sleep(.2)
                    raise AssertionError(('loopback authorization did not recover', states, status.get('code')))

            start_fixture()
            if interrupt_status:
                shutil.copyfile(Path(__file__).with_name('fixtures') / 'hold_status_reply.py', root / 'relay.py')
                docker('exec', '-d', mock, 'python3', '/probe/relay.py')
            until = time.monotonic() + 30
            while time.monotonic() < until:
                try:
                    targets = request(PREFIX + '/targets')['items']
                    if len(targets) == len(credentials) and all(len(t['models']) >= 2 or scope_skips and t['manual_disabled'] for t in targets):
                        break
                except (subprocess.CalledProcessError, AssertionError, ValueError):
                    pass
                time.sleep(.2)
            else:
                raise AssertionError('Synthetic credential did not register')
            connection = request(PREFIX + '/connection')
            assert connection['can_migrate'] and not connection['configured']
            configured = request(PREFIX + '/connection', {'mode':'configure','revision':connection['revision']}, 'PUT')
            assert configured['state'] == 'ready' and configured['source'] == 'saved'
            if queued_interruption:
                from smoke_quality_operations import verify_queued_interruption
                report = verify_queued_interruption(PREFIX, request, restart_with_fixture, root, targets, recorded_calls, mutation_log)
                report.update(plugin_version=manifest['plugin_version'], ui_version=manifest['ui_version'],
                              package_sha256=manifest['checksums'][archive.name], host=host_label, host_image=host,
                              platform=platform, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2) + '\n')
                return
            if policy_transition:
                from smoke_quality_operations import verify_policy_transition
                report = verify_policy_transition(PREFIX, request, restart_with_fixture, root, recorded_calls)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                return
            if quality_operations:
                from smoke_quality_operations import verify_operations
                report = verify_operations(PREFIX, request, restart_with_fixture, root, targets[0], credential, recorded_calls)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                print('Verified independent policies, cross-rule ownership, current enablement and new snapshots on isolated CPA.')
                return
            if scheduled_addition:
                from smoke_scheduled_addition import verify_scheduled_addition
                report = verify_scheduled_addition(PREFIX, request, restart_with_fixture, root, targets[0], credential, recorded_calls, mutation_log)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                print('Verified a newly uploaded credential ran on the next real cron tick after an empty round.')
                return
            if manual_readmission:
                from smoke_error_suspensions import verify_manual_readmission
                report = verify_manual_readmission(PREFIX, request, restart_with_fixture, root, targets[0], recorded_calls, mutation_log)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                print('Verified manual readmission and automatic cleanup of confirmed policy ownership after rule deletion and restart.')
                return
            if runtime_policy:
                from smoke_runtime_policy import verify_runtime
                models = targets[0]['models'][:2]
                report = verify_runtime(PREFIX, request, root, models, recorded_calls, mutation_log)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                print('Verified managed probes and error policy during an actual CPA runtime error.')
                return
            if credential_replacements:
                from smoke_credential_replacements import verify_replacements
                models = targets[0]['models'][:2]
                report = verify_replacements(PREFIX, request, restart_with_fixture, root, models, credential, run, recorded_calls)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                print('Verified same-name replacement and token rotation, new action ownership and retained original run evidence.')
                return
            if error_suspensions or rule_history_clear:
                from smoke_error_suspensions import verify_error_suspensions
                report = verify_error_suspensions(PREFIX, request, restart_with_fixture, root, targets, recorded_calls,
                                                  mutation_log, clear_history=rule_history_clear)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', live_account_calls=0)
                output.write_text(json.dumps(report, indent=2, ensure_ascii=False) + '\n')
                if rule_history_clear:
                    print('Verified cleared rule history with six confirmed suspensions and one ordinary run through restart.')
                else:
                    print('Verified six terminal error suspensions through manual runs, scheduled runs and restart.')
                return
            if scope_skips:
                verify_scope_skips(PREFIX, request, restart_with_fixture, root, targets, recorded_calls,
                                   mutation_log, manifest, output)
                print('Verified durable catalog preflight, explicit exclusions and zero calls for error-disabled targets.')
                return
            if upstream_errors:
                report = verify(PREFIX, request, root, targets, credential, recorded_calls, mutation_log)
                report.update(plugin_version=manifest['plugin_version'], package_sha256=manifest['checksums'][archive.name],
                              host=host_label, container=name, network='none', only_synthetic_credentials=True)
                output.write_text(json.dumps(report, indent=2) + '\n')
                print(f"Verified upstream error handling in {len(report['rounds'])} synthetic batches, with {len(report['cpa_writes'])} confirmed CPA writes.")
                return
            codex = next(t for t in targets if t['email'] == 'one@example.test')
            if interrupt_status:
                models = codex['models'][:2]
                suspended = rule('disable_credential', True)
                (root / 'round.json').write_text(json.dumps({'start': 0, 'outcomes': ['4', '4', '4', '5']}))
                if browser_delete:
                    driver = Path(__file__).with_name('verify_native_delete_windows.cjs')
                    browser_args = [mock, str(root), suspended['id']]
                    proc = subprocess.Popen(['node', driver, 'submit', *browser_args], stdin=subprocess.PIPE)
                    processes.callback(proc.wait)
                    processes.callback(proc.terminate)
                    proc.stdin.write(key.encode())
                    proc.stdin.close()
                    deadline = time.monotonic() + 55
                    while not (root / 'browser-prepared').exists():
                        if proc.poll() is not None or time.monotonic() >= deadline:
                            raise AssertionError('two browser confirmation dialogs did not open')
                        time.sleep(.04)
                batch = request(PREFIX + '/rules/run', {'id': suspended['id'], 'revision': suspended['revision']})
                assert batch['count'] == 2 and batch['skipped'] == 0, batch
                until = time.monotonic() + 20
                while not (root / 'status-applied').exists():
                    if time.monotonic() >= until:
                        raise AssertionError('CPA did not confirm the synthetic PATCH')
                    time.sleep(.05)
                initial_rows = request(PREFIX + '/runs?scope_batch_id=' + batch['scope_batch_id'])['items']
                initial = next(row for row in initial_rows if row['credential_email'] == 'one@example.test')
                peer = next(row for row in initial_rows if row['credential_email'] == 'native@example.test')
                assert peer['status'] == 'failed' and peer['preflight_detail']['code'] == 'unsupported_provider'
                assert initial['action_status'] == 'disable_pending'
                pending_rule = next(row for row in request(PREFIX + '/rules')['items'] if row['id'] == suspended['id'])
                marker, = pending_rule['handling']
                assert marker['state'] == 'disable_pending' and marker['can_acknowledge'] is False
                binding = {'rule_id': suspended['id'], 'auth_id': marker['auth_id'], 'action_id': marker['action_id']}
                ack = request(PREFIX + '/rules/handling/acknowledge', binding, allowed=(409,))
                assert ack['error']['code'] == 'conflict'
                detail_route = PREFIX + '/runs/detail?id=' + initial['id']
                snapshots = []
                keys = ['delete-during-write-a', 'delete-during-write-b']
                if delete_during_write:
                    if browser_delete:
                        (root / 'browser-submit').touch()
                        assert proc.wait(timeout=30) == 0
                        keys = json.loads((root / 'browser-keys').read_bytes())
                    for i, command_key in enumerate([] if browser_delete else keys):
                        if i == 1:
                            request(PREFIX + '/rules', {'id': suspended['id'], 'revision': suspended['revision'],
                                    'idempotency_key': command_key}, 'DELETE', allowed=(202,), discard_reply=True)
                            continue
                        receipt = request(PREFIX + '/rules', {'id': suspended['id'], 'revision': suspended['revision'],
                                          'idempotency_key': command_key}, 'DELETE', allowed=(202,))
                        assert receipt['kind'] == 'delete' and receipt['idempotency_key'] == command_key
                    deadline = time.monotonic() + 8
                    while time.monotonic() < deadline:
                        a, b = [request(PREFIX + '/rules/commands?idempotency_key=' + key) for key in keys]
                        if a['deletion'].get('waiting_reason') == 'waiting_for_external_write':
                            assert a['deletion'] == b['deletion'] and a['deletion']['pending_writes'] == 1
                            break
                        time.sleep(.05)
                    else:
                        raise AssertionError('deletion did not identify the in-flight CPA write')
                # Kill the CPA process while its confirmed adapter PATCH reply is held.
                # Reattach the mock to the restarted network namespace on each start.
                for cycle in range(2):
                    host_starts += 1
                    if cycle == 0:
                        docker('kill', name)
                        docker('rm', '-f', mock)
                        docker('start', name)
                    else:
                        docker('rm', '-f', mock)
                        docker('restart', name)
                    start_fixture()
                    docker('exec', '-d', mock, 'python3', '/probe/relay.py')
                    deadline = time.monotonic() + 30
                    while True:
                        try:
                            if request(PREFIX + '/connection')['state'] == 'ready':
                                break
                        except (subprocess.CalledProcessError, AssertionError, ValueError):
                            pass
                        if time.monotonic() >= deadline:
                            raise AssertionError('saved loopback authorization did not return after restart')
                        time.sleep(.15)
                    if delete_during_write:
                        for command_key in keys:
                            wait_deletion(PREFIX, request, command_key)
                        assert not request(PREFIX + '/rules')['items']
                        assert request(PREFIX + '/runs?rule_id=' + suspended['id'])['total'] == 0
                        assert request(detail_route, allowed=(404,))['error']['code'] == 'not_found'
                        assert not request(PREFIX + '/tasks?domain=quality')['items']
                    else:
                        detail = request(detail_route)
                        handling = next(r['handling'] for r in request(PREFIX + '/rules')['items'] if r['id'] == suspended['id'])
                        assert detail['action_status'] == 'credential_action_uncertain' and detail.get('credential_action') == 'disable_credential', detail['action_status']
                        assert len(handling) == 1 and handling[0]['state'] == 'attention' and detail['samples'] == initial['samples']
                        assert handling[0]['action_id'] == marker['action_id'] and handling[0]['can_acknowledge'] is True
                        run_ref = 'quality_run:' + initial['id']
                        task = request(PREFIX + '/tasks/detail?ref=' + quote(run_ref, safe=''))
                        attention = request(PREFIX + '/tasks?state=attention&domain=quality')
                        assert task['outcome_unknown'] and task['needs_attention'] and not task['active']
                        assert not attention['partial'] and any(row['ref'] == run_ref and row['outcome_unknown'] for row in attention['items'])
                        snapshots.append({'action_status': detail['action_status'], 'handling': handling[0]['state'],
                                          'run_task_outcome_unknown': task['outcome_unknown'],
                                          'samples': len(detail['samples']), 'patches': len(mutation_log()), 'disabled': True})
                    assert json.loads((root / 'auths/one.json').read_text())['disabled'] and len(recorded_calls()) == 4
                    assert mutation_log() == [('PATCH', '/v8/management/credentials/status')]
                if delete_during_write:
                    if browser_delete:
                        subprocess.run(['node', driver, 'recover', *browser_args], input=key.encode(),
                                       check=True, timeout=60)
                    output.write_text(json.dumps({'host': host_label, 'container': name, 'plugin_version': manifest['plugin_version'],
                                                  'package_sha256': manifest['checksums'][archive.name], 'network': 'none',
                                                  'before_kill': {'stage': a['deletion']['stage'], 'reason': a['deletion']['waiting_reason']},
                                                  'delete_keys': keys, 'keys_resolved_after_two_starts': 2,
                                                  'two_chrome_windows_closed_then_reopened': browser_delete,
                                                  'second_accepted_reply_dropped': True,
                                                  'runs_remaining': 0, 'tasks_remaining': 0, 'disabled': True,
                                                  'fake_model_calls': 4, 'cpa_status_writes': 1}, indent=2) + '\n')
                    print('Verified in-flight write, two deletion receipts and cleanup across process death.')
                    return
                for suffix, body in [('?rule_id=other', None), ('', {'rule_id': 'other'})]:
                    rejection = request(PREFIX + '/rules/run-history' + suffix, body, 'DELETE', allowed=(400,))
                    assert rejection['error']['code'] == 'invalid_request'
                assert request(PREFIX + '/runs/detail?id=' + peer['id'])['id'] == peer['id']
                assert request(PREFIX + '/rules/run-history', method='DELETE') == {'deleted': 1, 'kept': 1, 'kept_for_handling': 1}
                current_rule = next(r for r in request(PREFIX + '/rules')['items'] if r['id'] == suspended['id'])
                calls_before = len(recorded_calls())
                writes_before = mutation_log()
                delete_rule(PREFIX, request, current_rule, 'remove-verified-disabled')
                rules = request(PREFIX + '/rules')
                assert not rules.get('orphaned_handling') and not rules['items']
                assert request(detail_route, allowed=(404,))['error']['code'] == 'not_found'
                assert not request(PREFIX + '/tasks?domain=quality')['items']
                assert len(recorded_calls()) == calls_before and mutation_log() == writes_before
                assert json.loads((root / 'auths/one.json').read_text())['disabled']
                output.write_text(json.dumps({'plugin_version': manifest['plugin_version'], 'package_sha256': manifest['checksums'][archive.name],
                                              'host': host_label, 'container': name, 'network': 'none',
                                              'before': initial['action_status'], 'after_restarts': snapshots,
                                              'fake_model_calls': calls_before, 'cpa_status_writes': len(writes_before),
                                              'pending_acknowledge_status': 409, 'attention_after_restart': True,
                                              'uncertain_before_deletion': True, 'source_rows_after_deletion': 0,
                                              'cpa_disabled_after_delete': True, 'live_account_calls': 0}, indent=2)+'\n')
                print('Verified unknown-write protection, explicit deletion cleanup and unchanged CPA disablement.')
                return
            models = next(t['models'][:2] for t in targets if t['email'] == 'native@example.test')
            settings = request(PREFIX + '/settings')
            assert settings['capabilities']['credential_management'] and settings['capabilities']['management_session']
            mixed = ('4', '4', '4', '5')
            observer = rule('observe_only')
            rows = run(observer, mixed, target='native.json')
            assert rows[0]['action_status'] == 'observe_only'
            assert [s['quality_verdict'] for s in rows[0]['samples']] == ['correct', 'correct', 'correct', 'incorrect']
            request('/v8/management/credentials?name=native.json', method='DELETE')
            models = codex['models'][:2]
            pause = rule('disable_credential', True)
            rows = run(pause, mixed, 'disable')
            assert len(rows) == 1 and rows[0]['action_status'] == 'credential_suspended', rows
            assert rows[0]['credential_email'] == 'one@example.test'
            assert json.loads((root / 'auths/one.json').read_text())['disabled'] is True
            assert run(pause, mixed)[0]['action_status'] == 'credential_kept_disabled'
            rows = run(pause, write='enable')
            assert len(rows) == 1 and rows[0]['action_status'] == 'credential_restored', rows
            assert json.loads((root / 'auths/one.json').read_text())['disabled'] is False
            assert [c['disabled'] for c in recorded_calls()] == [False] * 8 + [True] * 8
            removal = rule('delete_credential')
            rows = run(pause, ('4', '4', '4', 'commentary_then_final'))
            assert [s['quality_verdict'] for s in rows[0]['samples']] == ['correct'] * 4
            assert rows[0]['samples'][-1]['output'] == '4'
            for action in (pause, removal):
                for outcome in ('timeout', 'refusal', 'truncated', 'not an integer', 5,
                                'commentary_only', 'ambiguous_answers', 'user_message', 'missing_item_status'):
                    valid = ('4', '4', '4') if outcome == 5 else ('4', '4', '5')
                    rows = run(action, (*valid, outcome))
                    assert rows[0]['action_status'] == 'insufficient_evidence'
                    expected = ['correct' if answer == '4' else 'incorrect' for answer in valid] + ['unknown']
                    assert [s['quality_verdict'] for s in rows[0]['samples']] == expected
                    last = rows[0]['samples'][-1]
                    assert last.get('reason') or last.get('error'), last
                    if outcome == 'missing_item_status':
                        assert last.get('output') == '4' and last.get('error'), last
                    assert not json.loads((root / 'auths/one.json').read_text())['disabled']
            rows = run(pause, mixed, 'disable')
            assert rows[0]['action_status'] == 'credential_suspended', rows
            rows = run(pause, ('4', '4', '4', 'user_message'))
            assert rows[0]['samples'][-1]['quality_verdict'] == 'unknown'
            assert json.loads((root / 'auths/one.json').read_text())['disabled']
            request('/v8/management/credentials/status', {'name': 'one.json', 'auth_index': codex['auth_index'], 'disabled': True}, 'PATCH')
            # A same-entry status write between rounds does not end answer ownership.
            assert run(pause, write='enable')[0]['action_status'] == 'credential_restored'
            request('/v8/management/credentials/status', {'name': 'one.json', 'auth_index': codex['auth_index'], 'disabled': False}, 'PATCH')
            request(PREFIX + '/targets')
            current = next(r for r in request(PREFIX + '/rules')['items'] if r['id'] == pause['id'])
            assert current['enabled'] and not current.get('handling')
            directory = rule('disable_credential', True, 'all_credentials')
            request('/v8/management/credentials/status', {'name': 'one.json', 'auth_index': codex['auth_index'], 'disabled': True}, 'PATCH')
            # Wait for CPA's file watcher before freezing a fresh manual-disable round.
            time.sleep(1)
            observation_all = rule('observe_only', False, 'all_credentials')
            assert run(observation_all)[0]['action_status'] == 'observe_only'
            assert run(rule('observe_only')) == []
            assert json.loads((root / 'auths/one.json').read_text())['disabled']
            assert run(directory, mixed)[0]['action_status'] == 'credential_kept_disabled'
            assert json.loads((root / 'auths/one.json').read_text())['disabled']
            assert run(directory, write='enable')[0]['action_status'] == 'credential_restored'
            assert not json.loads((root / 'auths/one.json').read_text())['disabled']
            assert all(c['disabled'] for c in recorded_calls()[-8:])
            rows = run(removal, mixed, 'delete')
            assert rows[0]['action_status'] == 'credential_removed', rows
            assert not (root / 'auths/one.json').exists()
            assert request('/v8/management/credentials')['files'] == []
            assert run(removal) == []
            request('/v8/management/credentials?name=two.json', credential('two'))
            until = time.monotonic() + 10
            while time.monotonic() < until:
                if request(PREFIX + '/targets')['items']:
                    break
                time.sleep(.2)
            rows = run(removal, mixed, 'delete', 'two.json')
            assert len(rows) == 1 and rows[0]['action_status'] == 'credential_removed', rows
            assert not (root / 'auths/two.json').exists()
            request('/v8/management/credentials?name=three.json', credential('three'))
            until = time.monotonic() + 10
            while time.monotonic() < until:
                if any(t.get('models') for t in request(PREFIX + '/targets')['items']):
                    break
                time.sleep(.2)
            rows = run(directory, mixed, 'disable', 'three.json')
            assert len(rows) == 1 and rows[0]['action_status'] == 'credential_suspended', rows
            orphan = rows[0]['id']
            request('/v8/management/credentials?name=three.json', method='DELETE')
            assert run(directory, target='three.json') == []
            until = time.monotonic() + 10
            while time.monotonic() < until:
                saved = next(r for r in request(PREFIX + '/rules')['items'] if r['id'] == directory['id'])
                if not saved.get('handling'):
                    assert saved['enabled'] and saved['revision'] == directory['revision']
                    break
                time.sleep(2)
            else:
                raise AssertionError('Deleted credential retained its suspension')
            assert orphan in [r['id'] for r in request(PREFIX + '/runs')['items']]
            cleared = request(PREFIX + '/rules/run-history', method='DELETE')
            assert cleared['deleted'] > 0 and cleared['kept'] == 0, cleared
            assert request(PREFIX + '/runs?source=scheduled_probe')['total'] == 0
            before = len(recorded_calls())
            writes_before_restart = mutation_log()
            restart_with_fixture(await_management=True)
            until = time.monotonic() + 30
            while True:
                try:
                    if request(PREFIX + '/settings')['capabilities']['management_session']:
                        break
                except (subprocess.CalledProcessError, AssertionError, json.JSONDecodeError):
                    pass
                if time.monotonic() >= until:
                    raise AssertionError('Plugin did not become ready after restart')
                time.sleep(.2)
            assert run(removal) == []
            assert orphan not in [r['id'] for r in request(PREFIX + '/runs')['items']]
            assert before == len(recorded_calls()) and writes_before_restart == mutation_log()
            report = {
                'plugin_version': manifest['plugin_version'], 'package_sha256': manifest['checksums'][archive.name],
                'host': host_label, 'container': name, 'network': 'none', 'only_synthetic_credentials': True,
                'suspend_and_whole_round_restore': True, 'recovery_probes_remained_disabled': True,
                'incomplete_never_mutates': True, 'operator_disable_preserved': True,
                'manual_enablement_keeps_rule_configuration': True, 'exact_file_removal': True, 'dynamic_new_credentials': True,
                'restart_no_replay': True, 'fake_model_calls': before, 'live_account_calls': 0, 'rounds': measured,
            }
            output.write_text(json.dumps(report, indent=2)+'\n')
            print('CPA management policy checks passed on the isolated package-matched host.')
        finally:
            # Every request here runs inside this invocation's network=none
            # namespace, on scratch credentials created above. There is no URL
            # or container-name input that can redirect cleanup to a live CPA.
            failure = sys.exc_info()[0]
            verification = {} if failure is None else {'status': 'failed', 'failure_type': failure.__name__}
            cleanup = {}
            try:
                if failure is None:
                    verification.update(json.loads(output.read_text()))
                cleanup['rules_deleted_via_api'] = []
                for rule in rule_inventory(PREFIX, request):
                    if rule.get('deletion_command_id'):
                        wait_deletion(PREFIX, request, rule['deletion_command_id'])
                    else:
                        delete_rule(PREFIX, request, rule, 'cleanup-' + rule['id'])
                    cleanup['rules_deleted_via_api'].append(rule['id'])
                if failure is not None:
                    path = PREFIX + '/runs?source=manual_test&view=summary&limit=100&offset='
                    offset = 0
                    cancelled = []
                    while True:
                        page = request(path + str(offset))
                        for run in page['items']:
                            if run['status'] in ('queued', 'running'):
                                request(PREFIX + '/runs/cancel', {'id': run['id']})
                                cancelled.append(run['id'])
                        offset += len(page['items'])
                        if offset >= page['total']:
                            break
                        assert page['items']
                    cleanup['manual_cancellation_requests'] = cancelled
                    (root / 'hold-sample').unlink(missing_ok=True)
                    deadline = time.monotonic() + 20
                    for run_id in cancelled:
                        while not request(PREFIX + '/runs/detail?id=' + run_id).get('completed_at'):
                            if time.monotonic() >= deadline:
                                raise AssertionError('isolated manual run did not finish cancellation')
                            time.sleep(.1)
                manual = request(PREFIX + '/runs/history', method='DELETE')
                cleanup['manual_history'] = manual
                assert not manual.get('kept')
                cleanup['credentials_deleted_via_api'] = []
                for path in sorted((root / 'auths').glob('*.json')):
                    request('/v8/management/credentials?name=' + quote(path.name, safe=''), method='DELETE')
                    cleanup['credentials_deleted_via_api'].append(path.name)
                if scheduled_addition or policy_transition:
                    request('/v8/management/config/api-keys/codex', [], 'PUT')
                    assert not request('/v8/management/config/api-keys/codex')
                assert not request('/v8/management/credentials')['files']
                assert request(PREFIX + '/runs')['total'] == 0 and not rule_inventory(PREFIX, request)
                audit = request(PREFIX + '/history?limit=100&offset=0')
                audit_count, audit_offset = audit['total'], 0
                while True:
                    for event in audit['items']:
                        assert not event.get('rule_id') and not event.get('run_id'), (event['kind'], 'orphaned audit link')
                    audit_offset += len(audit['items'])
                    if audit_offset >= audit_count:
                        break
                    assert audit['items']
                    audit = request(PREFIX + '/history?limit=100&offset=' + str(audit_offset))
                tasks = request(PREFIX + '/tasks?domain=quality')
                assert not tasks['partial'] and tasks['counts']['total'] == 0, tasks
                cleanup.update(quality_runs_remaining=0, quality_tasks_remaining=0, unassociated_audits=audit_count,
                               provider_group_removed=scheduled_addition or policy_transition)
            except Exception as exc:
                cleanup['api_cleanup_error'] = type(exc).__name__
                if failure is None:
                    verification['status'] = 'failed'
                    raise
            finally:
                for container in (mock, name):
                    subprocess.run(['docker', 'rm', '-f', container], check=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                remaining = set(docker('ps', '-a', '--format', '{{.Names}}').decode().splitlines())
                cleanup['removed_containers'] = [container for container in (name, mock) if container not in remaining]
                verification.update(run_id=name, container=name, network='none', cleanup=cleanup,
                                    inventory={'rule_ids': sorted(created_rules), 'observed_run_ids': sorted(created_runs),
                                               'observed_batch_ids': sorted(batch_ids), 'fixture_credential_names': sorted(observed_credentials),
                                               'synthetic_model_calls': len(recorded_calls()), 'container_starts': host_starts,
                                               'client_requests': dict(sorted(request_counts.items()))})
                output.write_text(json.dumps(verification, indent=2, ensure_ascii=False) + '\n')
                assert len(cleanup['removed_containers']) == 2, 'isolated test container still present'

if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('package', type=Path)
    parser.add_argument('output', type=Path)
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--browser-delete-during-write', action='store_true', help='use two Chrome contexts and lose the second real deletion acknowledgment before process death')
    modes.add_argument('--delete-during-write', action='store_true', help='kill the isolated host during accepted deletion and an in-flight external write')
    modes.add_argument('--interrupt-status', action='store_true')
    modes.add_argument('--upstream-errors', action='store_true', help='verify per-error policies and batch continuation')
    modes.add_argument('--scope-skips', action='store_true', help='verify catalog checks alongside probes and unexecuted disabled objects')
    modes.add_argument('--error-suspensions', action='store_true', help='verify error-disabled credentials stay excluded after restart and real cron triggers')
    modes.add_argument('--credential-replacements', action='store_true', help='verify an enabled replacement or renewed file can be tested and handled with current evidence')
    modes.add_argument('--runtime-policy', action='store_true', help='induce an official-host runtime error and verify current probe evidence and writes')
    modes.add_argument('--manual-readmission', action='store_true', help='verify manual tests while disabled and rule readmission after external CPA enablement')
    modes.add_argument('--scheduled-addition', action='store_true', help='verify a dynamic timer discovers a credential added after an empty round without panel traffic')
    modes.add_argument('--rule-history-clear', action='store_true', help='clear completed history while preserving confirmed error dispositions through restart')
    modes.add_argument('--policy-transition', action='store_true', help='hold policy verification across history clear and process termination')
    modes.add_argument('--queued-interruption', action='store_true', help='kill with one worker held and a different credential still queued')
    modes.add_argument('--quality-operations', action='store_true', help='verify independent policies, cross-rule error precedence and same-entry recovery')
    args = parser.parse_args()
    main(args.package.resolve(), args.output.resolve(), args.interrupt_status, args.upstream_errors, args.scope_skips, args.error_suspensions, args.credential_replacements, args.runtime_policy, args.manual_readmission, args.scheduled_addition, args.rule_history_clear, args.quality_operations, args.delete_during_write, args.policy_transition, args.queued_interruption, args.browser_delete_during_write)
