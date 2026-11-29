"""Check a packaged UI on an empty, network-isolated official CPA container."""
import argparse
import base64
import hashlib
from http.client import parse_headers
from io import BytesIO
import json
import os
import secrets
import subprocess
import tempfile
import time
import uuid
import zipfile
from pathlib import Path
from release_support import validate_package_ui, verify_public_assets


ROOT = Path(__file__).resolve().parents[1]
HOST = 'cliproxyapi:8.0.76-local'
CURL = 'golang:1.26-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0'
PREFIX = '/v0/management/plugins/credential-ops'


def docker(*args, **kwargs):
    return subprocess.run(['docker', *args], stdout=subprocess.PIPE, check=True, **kwargs).stdout


def digest(data):
    return hashlib.sha256(data).hexdigest()


def check_backend_connection(phase, get, fetch, prefix):
    path = prefix + '/connection'
    assert get(path)[0] == 401
    if phase == 'load':
        state = fetch(path)
        assert state['state'] == 'unconfigured' and state['can_migrate']
        status, body = get(path, True, {'revision': state['revision'], 'mode':'configure'}, method='PUT')
        assert status == 200 and json.loads(body)['state'] == 'ready', (status, body)
    else:
        until = time.monotonic() + 30
        while time.monotonic() < until:
            state = fetch(path)
            if state['state'] == 'ready' and state['source'] == 'saved':
                break
            time.sleep(.2)
        else:
            raise AssertionError('Backend did not restore its verified connection')


def check(package, output, quality_scope=False, provider_targets=False, provider_fixture=None, cleanup=None):
    manifest = json.loads((package / 'build-manifest.json').read_bytes())
    revalidates = validate_package_ui(manifest, ROOT)
    routing_qa = manifest.get('qa_variant') == 'quality-routing'
    installed_runtime = bool(manifest.get('local_installed_runtime'))
    if routing_qa:
        assert manifest['embedded_login_runtime'] is False and manifest['runtime_version'] is None
    if installed_runtime:
        assert not routing_qa and manifest['embedded_login_runtime'] is False and manifest['runtime_version']
    if manifest['platform'] != 'linux' or manifest['arch'] not in ('amd64', 'arm64'):
        raise ValueError('offline package check requires a supported Linux native build')
    archive = package / f'credential-ops_{manifest["plugin_version"]}_linux_{manifest["arch"]}.zip'
    assert digest(archive.read_bytes()) == manifest['checksums'][archive.name]
    name = 'mq-ui-check-' + uuid.uuid4().hex[:12]
    key = secrets.token_urlsafe(32)

    def get(route, auth=False, payload=None, idempotency=None, method=None, *, headers=False, etag=None, if_match=None, prefer_async=False):
        args = ['run', '--rm', '--pull=never', '--network', f'container:{name}', '-i', CURL, 'curl', '-qsS', '--noproxy', '*', '--max-time', '5', '-w', '\n%{http_code}']
        # Send the disposable token through stdin, not process arguments.
        if auth:
            args.extend(['--header', '@-'])
        if payload is not None:
            args.extend(['--header', 'Content-Type: application/json', '--data-binary', json.dumps(payload)])
        if method:
            args.extend(['-X', method])
        if idempotency:
            args.extend(['--header', 'Idempotency-Key: ' + idempotency])
        if headers:
            args.extend(['--dump-header', '-'])
        if etag:
            args.extend(['--header', 'If-None-Match: ' + etag])
        if prefer_async:
            args.extend(['--header', 'Prefer: respond-async'])
        if if_match:
            args.extend(['--header', 'If-Match: ' + if_match])
        raw = docker(*args, 'http://127.0.0.1:18379' + route, input=(f'Authorization: Bearer {key}\n'.encode() if auth else b''), stderr=subprocess.PIPE)
        body, status = raw.rsplit(b'\n', 1)
        if headers:
            head, body = body.split(b'\r\n\r\n', 1)
            return int(status), body, parse_headers(BytesIO(head.split(b'\r\n', 1)[1] + b'\r\n\r\n'))
        return int(status), body

    def fetch(route):
        status, body = get(route, True)
        assert status == 200, (route, status)
        return json.loads(body)

    commands_supported = tuple(map(int, manifest['plugin_version'].split('.'))) >= (0, 32, 0)

    def wait_receipt(path, field):
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            receipt = fetch(path)
            if receipt[field] not in ('accepted', 'running'):
                assert receipt[field] == 'completed', (path, receipt[field])
                return receipt
            time.sleep(.1)
        raise AssertionError('offline command did not complete: ' + path)

    with tempfile.TemporaryDirectory(prefix='mq-ui-check-') as tmp:
        root = Path(tmp)
        for directory in ['auths', 'plugins', 'data']:
            (root / directory).mkdir()
        with zipfile.ZipFile(archive) as z:
            assert z.namelist() == ['credential-ops.so']
            library = z.read('credential-ops.so')
            assert digest(library) == manifest['checksums']['credential-ops.so']
            (root / 'plugins/credential-ops.so').write_bytes(library)
        config = {
            'config-version': 8, 'server': {'host': '127.0.0.1', 'port': 18379, 'discovery': {'enabled': False}, 'kv-store': {'path': '/probe/kv.db'}},
            'management': {'secret-key': key, 'disable-control-panel': True, 'disable-auto-update-panel': True},
            'oauth': {'auth-dir': '/probe/auths'}, 'plugins': {'enabled': True, 'dir': '/probe/plugins', 'configs': {'credential-ops': {'enabled': True, 'data_dir': '/probe/data', 'scheduling_enabled': False}}},
        }
        if provider_targets:
            from smoke_provider_targets import ProviderFixture
            suppliers = (provider_fixture or ProviderFixture)(root, config)
        if quality_scope:
            config['api-keys'] = {'codex': [{'name': 'catalog-only', 'base-url': 'http://127.0.0.1:18887/v1', 'keys': [{'api-key': 'fixture-catalog-only'}], 'models': [{'name': 'offline-model', 'alias': 'offline-model'}]}]}
            for synthetic in ('fixture-one', 'fixture-two'):
                (root / 'auths' / (synthetic + '.json')).write_text(json.dumps({'type':'kimi', 'access_token':synthetic, 'base_url':'http://127.0.0.1:18887'}))
        (root / 'config.yaml').write_text(json.dumps(config))
        docker('run', '-d', '--pull=never', '--network', 'none', '--name', name,
               '--user', f'{os.getuid()}:{os.getgid()}',
               '-e', 'TZ=Asia/Kathmandu', '-e', ('CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:18888' if provider_targets else 'CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:18379'), '--mount', f'type=bind,source={root},target=/probe', HOST, './CLIProxyAPI', '--config', '/probe/config.yaml', '--standalone', '--local-model')
        try:
            phases = []
            for phase in ['load', 'restart']:
                if phase == 'restart':
                    docker('restart', name)
                until = time.monotonic() + 30
                while time.monotonic() < until:
                    try:
                        status, body = get('/v8/management/plugins', True)
                        entries = json.loads(body)['plugins'] if status == 200 else []
                        if any(e['id'] == 'credential-ops' and e['registered'] and e['effective_enabled'] for e in entries):
                            break
                    except (subprocess.CalledProcessError, ValueError):
                        pass
                    time.sleep(.2)
                else:
                    raise RuntimeError(f'Isolated CPA did not register the plugin: {phase}')
                entry = next(e for e in entries if e['id'] == 'credential-ops')
                assert entry['metadata']['version'] == manifest['plugin_version']
                assert entry['metadata']['name'] == 'Credential Ops'
                assert entry['metadata']['github_repository'] == 'https://github.com/Cengyj/cpa-credential-ops'
                assert get(PREFIX + '/settings')[0] == 401
                assert get('/v0/resource/plugins/credential-ops/connection')[0] == 404
                assert get(PREFIX + '/runs/history', method='DELETE')[0] == 401
                if not provider_targets or phase == 'load':
                    status, cleared = get(PREFIX + '/runs/history', True, method='DELETE')
                    assert status == 200 and json.loads(cleared) == {'deleted': 0, 'kept': 0}
                assert get('/v0/resource/plugins/credential-ops/login/accounts')[0] == 404
                capabilities = fetch(PREFIX + '/login/capabilities')
                if routing_qa:
                    assert not capabilities.get('runtime') and not capabilities['methods']['password_totp']['available']
                    runtime_version = None
                else:
                    runtime_version = capabilities['runtime']['runtime_version']
                    assert runtime_version == manifest['runtime_version']
                converted = False
                if not provider_targets:
                    check_backend_connection(phase, get, fetch, PREFIX)
                if quality_scope:
                    assert get(PREFIX + '/rules/scheduling', payload={'expected': False, 'enabled': True}, method='PUT')[0] == 401
                    settings = fetch(PREFIX + '/settings')
                    assert settings['scheduling_enabled'] is False and not settings['capabilities']['quality_pause']
                    preview = PREFIX + '/rules/question-preview?id='
                    assert get(preview + 'logic-candy')[0] == 401
                    assert all('answer' not in q for q in fetch(PREFIX + '/questions')['items'])
                    assert fetch(preview + 'logic-candy')['answer'] == '21'
                    assert get(preview + 'random-linear', True)[0] == 404
                    targets = fetch(PREFIX + '/targets')['items']
                    active = [t for t in targets if t['runtime_status'] == 'active' and t['effective_available']]
                    assert len(targets) == 3 and len(active) == 2 and all(t['models'] for t in active), targets
                    assert not settings.get('include_provider_targets')
                    assert len([t for t in targets if t.get('is_provider') and t['runtime_status'] == 'registered']) == 1
                    registered_models = ['kimi-k2.5', 'kimi-k2.6']
                    assert all(set(registered_models) <= set(t['models']) for t in active)
                    if phase == 'load':
                        body = {'name': 'scope-fixture', 'enabled': True, 'target_scope': 'all_enabled', 'models': registered_models, 'question_id': 'logic-boxes', 'samples': 2, 'parameters': {'reasoning_effort': 'high'}}
                        creation = dict(body, idempotency_key='fixture-create-rule') if commands_supported else body
                        status, data = get(PREFIX + '/rules', True, creation)
                        assert status == 200, (status, data)
                        rule = json.loads(data)
                        if commands_supported:
                            status, duplicate = get(PREFIX + '/rules', True, creation)
                            assert status == 200 and json.loads(duplicate)['id'] == rule['id']
                            assert fetch(PREFIX + '/rules/commands?idempotency_key=fixture-create-rule')['rule_id'] == rule['id']
                        assert rule['target_scope'] == 'all_enabled' and not rule.get('auth_id') and fetch(PREFIX + '/runs')['total'] == 0
                        assert rule['cron'] == '*/30 * * * *' and rule['max_results'] == 100 and rule['next_run'].startswith('0001-') and not rule['scheduling_enabled']
                        assert not any(k in rule for k in ('interval_seconds', 'timezone', 'retention_days'))
                        for extra in ({'cron': '65 * * * *'}, {'cron': ''}, {'max_results': 201}, {'parameters': {'reasoning_effort': 'auto'}}, {'parameters': {'reasoning_effort': 'minimal'}}):
                            assert get(PREFIX + '/rules', True, dict(body, **extra))[0] == 400
                        retired = dict(body, id=rule['id'], revision=rule['revision'], parameters={'reasoning_effort': 'minimal'})
                        assert get(PREFIX + '/rules', True, retired, method='PUT')[0] == 400
                        scope_path = PREFIX + '/rules/scheduling'
                        for expected, enabled, wanted in [(False, True, 200), (False, True, 409), (True, False, 200)]:
                            assert get(scope_path, True, {'expected': expected, 'enabled': enabled}, method='PUT')[0] == wanted
                        assert fetch(PREFIX + '/settings') == settings
                        # Capture only the selected fields from this offline fixture, never real credentials or prompts.
                        fake = """from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
import json
class Mock(BaseHTTPRequestHandler):
 def do_POST(self):
  payload=json.loads(self.rfile.read(int(self.headers['Content-Length'])));model=payload['model']
  key=self.headers.get('Authorization','')
  if key not in ('Bearer fixture-one','Bearer fixture-two') or not model: self.send_error(400); return
  with open('/tmp/calls','a') as f: f.write(json.dumps([key,model,payload.get('thinking')])+ '\\n')
  if payload.get('stream'):
   part={'id':'offline','object':'chat.completion.chunk','model':model,'choices':[{'index':0,'delta':{'role':'assistant','content':'offline sample'},'finish_reason':None}]}
   chunks=[json.dumps(part)];part['choices']=[{'index':0,'delta':{},'finish_reason':'stop'}];chunks.extend([json.dumps(part),'[DONE]']);b=''.join('data: '+c+'\\n\\n' for c in chunks).encode();mime='text/event-stream'
  else:
   b=json.dumps({'model':model,'choices':[{'index':0,'message':{'role':'assistant','content':'offline sample'},'finish_reason':'stop'}], 'usage':{'prompt_tokens':2,'completion_tokens':1,'total_tokens':3}}).encode();mime='application/json'
  self.send_response(200);self.send_header('Content-Type',mime);self.send_header('Content-Length',str(len(b)));self.end_headers();self.wfile.write(b)
ThreadingHTTPServer(('127.0.0.1',18887),Mock).serve_forever()"""
                        mock = name + '-mock'
                        docker('run', '-d', '--pull=never', '--name', mock, '--network', f'container:{name}', CURL, 'python3', '-u', '-c', fake)
                        try:
                            history, total_calls, observed = {}, 0, {}
                            # These two Kimi models expose only low/high; never promote these wire observations to a universal mapping.
                            for requested, wire in [('high','high'),('low','low'),('medium','low'),('xhigh','high'),('max','high')]:
                                if requested != 'high':
                                    params = {'reasoning_effort':requested,'stream':requested in ('medium','xhigh')}
                                    update = dict(body, id=rule['id'], revision=rule['revision'], parameters=params)
                                    status, data = get(PREFIX + '/rules', True, update, method='PUT')
                                    assert status == 200, (status, data)
                                    rule = json.loads(data)
                                assert rule['parameters']['reasoning_effort'] == requested
                                command = {'id': rule['id'], 'revision': rule['revision']}
                                if commands_supported:
                                    command['idempotency_key'] = 'fixture-run-' + requested
                                status, data = get(PREFIX + '/rules/run', True, command)
                                receipt = json.loads(data)
                                if commands_supported:
                                    path = PREFIX + '/rules/commands?idempotency_key=' + command['idempotency_key']
                                    receipt = wait_receipt(path, 'state')['result']
                                    repeat_status, repeated = get(PREFIX + '/rules/run', True, command)
                                    assert repeat_status == 202 and json.loads(repeated)['result']['scope_batch_id'] == receipt['scope_batch_id']
                                assert status == 202 and receipt['count'] == 2 and receipt['skipped'] == 0, receipt
                                batch = receipt['scope_batch_id']; history[batch] = requested
                                batch_path = PREFIX + '/runs?source=scheduled_probe&scope_batch_id=' + batch
                                for _ in range(20):
                                    batch_rows = fetch(batch_path)['items']
                                    children = [r for r in batch_rows if r['config']['auth_id'] in {t['auth_id'] for t in active}]
                                    if len(children) == 2 and all(r['status'] == 'completed' for r in children): break
                                    time.sleep(.1)
                                assert len(batch_rows) == len(children) == 2
                                assert {r['config']['auth_id'] for r in children} == {t['auth_id'] for t in active}
                                assert all(r['status'] == 'completed' and r['config']['models'] == registered_models and r['config']['parameters']['reasoning_effort'] == requested and len(r['samples']) == 4 and all(s['execution_status'] == 'completed' and s['output'] == 'offline sample' and not s['comparable'] for s in r['samples']) for r in children), (requested, [(r['status'],r.get('error'),r['samples']) for r in children])
                                calls = [json.loads(line) for line in docker('exec', mock, 'cat', '/tmp/calls').decode().splitlines()][total_calls:]
                                assert sorted((key, model) for key, model, _ in calls) == sorted((key, model) for key in ('Bearer fixture-one','Bearer fixture-two') for model in ('k2.5','k2.6') for _ in range(2)), calls
                                assert all(thinking == {'type':'enabled','effort':wire} for _, _, thinking in calls), (requested, calls)
                                observed[requested] = calls[0][2]['effort']; total_calls += len(calls)
                        finally:
                            docker('rm', '-f', mock)
                        body.pop('enabled')
                        empty_write = dict(body, models=['not-registered'], name='no matching model', activation='start', cron='15 10 * * *', max_results=7, parameters={'reasoning_effort':'max'})
                        status, data = get(PREFIX + '/rules', True, empty_write); assert status == 200
                        empty = json.loads(data); assert empty['next_run_local'].endswith('T10:15:00+05:45') and empty['next_run'].endswith('T04:30:00Z')
                        assert empty['timer_active'] and empty['enabled'] and empty['scheduling_enabled'] and not fetch(PREFIX + '/settings')['scheduling_enabled']
                        status, data = get(PREFIX + '/rules/run', True, {'id': empty['id'], 'revision': empty['revision']})
                        receipt = json.loads(data)
                        assert status == 202 and receipt['count'] == 2 and receipt['skipped'] == 0, receipt
                        empty_details = []
                        for _ in range(30):
                            empty_rows = fetch(PREFIX + '/runs?scope_batch_id=' + receipt['scope_batch_id'])['items']
                            if len(empty_rows) == 2 and all(r['status'] not in ('queued','running') for r in empty_rows): break
                            time.sleep(.1)
                        assert len(empty_rows) == 2
                        for row in empty_rows:
                            assert not row['samples'] and not row.get('skip_detail')
                            detail = row.get('preflight_detail')
                            assert row['config']['auth_id'] in {t['auth_id'] for t in active}
                            assert row['status'] == 'completed' and detail['code'] == 'missing_model' and detail['model'] == 'not-registered'
                    else:
                        stored_runs = fetch(PREFIX + '/runs')
                        assert stored_runs['total'] == len(stored_runs['items']) == 2 * len(history) + 2 == 12
                        summaries = fetch(PREFIX + '/runs?source=scheduled_probe&view=summary')
                        assert summaries['total'] == len(summaries['items']) == stored_runs['total']
                        for row, full in zip(summaries['items'], stored_runs['items']):
                            assert row['id'] == full['id'] and row['config']['models'] == full['config']['models']
                            assert 'prompt' not in row['config']['question'] and all('output' not in sample for sample in row['samples'])
                            assert [s['quality_verdict'] for s in row['samples']] == [s['quality_verdict'] for s in full['samples']]
                        completed_id = next(row['id'] for row in summaries['items'] if row['status'] == 'completed' and row['samples'])
                        detail = fetch(PREFIX + '/runs/detail?id=' + completed_id)
                        assert detail['config']['question']['prompt'] and detail['samples'][0]['output'] == 'offline sample'
                        assert all(r['config']['parameters']['reasoning_effort'] == history[r['config']['scope_batch_id']] for r in stored_runs['items'] if r['config']['rule_id'] == rule['id'])
                        stored_rules = fetch(PREFIX + '/rules')['items']; assert len(stored_rules) == 2
                        assert all(r['parameters']['reasoning_effort'] == 'max' for r in stored_rules)
                        saved = next(r for r in stored_rules if r['id'] == empty['id'])
                        dispatch = saved['last_scope_dispatch']
                        assert dispatch['matched'] == 2 and dispatch['skipped'] == 0 and dispatch.get('details', []) == empty_details
                        assert all(saved[k] == empty[k] for k in ('cron','max_results','next_run','next_run_local','parameters','target_scope','timer_active'))
                        assert saved['timer_active'] and not next(r for r in stored_rules if r['id'] == rule['id'])['timer_active']
                        assert not fetch(PREFIX + '/settings')['scheduling_enabled']
                        stop = dict(empty_write, id=saved['id'], revision=saved['revision'], activation='stop')
                        status, data = get(PREFIX + '/rules', True, stop, method='PUT')
                        assert status == 200 and not json.loads(data)['timer_active'] and json.loads(data)['next_run'].startswith('0001-')
                    history_page = fetch(PREFIX + '/runs?source=scheduled_probe&rule_id=' + rule['id'] + '&offset=8&limit=1')
                    assert history_page['total'] == 10 and len(history_page['items']) == 1 and history_page['items'][0]['config']['rule_id'] == rule['id']
                    assert fetch(PREFIX + '/runs?source=scheduled_probe&rule_id=' + empty['id'])['total'] == 2
                    assert fetch(PREFIX + '/runs?source=manual_test&rule_id=' + rule['id'])['total'] == 0
                elif provider_targets:
                    provider_report = suppliers.verify(phase, get, fetch, docker, name, CURL, PREFIX)
                elif capabilities.get('credential_conversion'):
                    accounts = []
                    for suffix in ('one', 'two'):
                        account, user, email = 'fixture-account-' + suffix, 'fixture-user-' + suffix, suffix + '@example.test'
                        claims = {'exp': 1999999999, 'email': email, 'https://api.openai.com/auth': {'chatgpt_account_id': account, 'chatgpt_user_id': user}, 'fixture_padding': 'x' * 1420}
                        token = 'e30.' + base64.urlsafe_b64encode(json.dumps(claims).encode()).decode().rstrip('=') + '.synthetic'
                        credentials = {'access_token': token, 'refresh_token': 'synthetic-' + suffix, 'account_id': account, 'chatgpt_account_id': account, 'chatgpt_user_id': user, 'email': email}
                        if suffix == 'one':
                            credentials['id_token'] = token
                        accounts.append({'name': suffix, 'platform': 'openai', 'type': 'oauth', 'credentials': credentials, 'extra': {}, 'concurrency': 1, 'priority': 1})
                    source = json.dumps({'type': 'sub2api-data', 'version': 1, 'exported_at': '2026-11-20T00:00:00Z', 'proxies': [], 'accounts': accounts}, indent=2)
                    preview = PREFIX + '/login/conversion/preview'
                    upload = PREFIX + '/login/conversion/upload'
                    assert get(preview, payload={'source': source})[0] == 401
                    assert get(upload, payload={'source': source, 'indexes': [0, 1]}, idempotency='unauthenticated')[0] == 401
                    status, data = get(preview, True, {'source': source})
                    assert status == 200
                    candidates = json.loads(data)['items']
                    assert [(c['index'], c['status']) for c in candidates] == [(0, 'ready'), (1, 'ready')]
                    assert all(c['credential']['type'] == 'codex' for c in candidates) and 'id_token' not in candidates[1]['credential']
                    request = {'source': source, 'indexes': [0, 1]}
                    if commands_supported and phase == 'load':
                        status, data = get(upload, True, request, 'synthetic-load', prefer_async=True)
                        assert status == 202 and json.loads(data)['id'] == 'synthetic-load'
                        saved_batch = wait_receipt(PREFIX + '/login/batches?id=synthetic-load', 'status')
                        status, data = get(upload, True, request, 'synthetic-load', prefer_async=True)
                        assert status == 202 and json.loads(data)['completed'] == 2
                        receipts = saved_batch['items']
                    else:
                        if commands_supported:
                            assert fetch(PREFIX + '/login/batches?id=synthetic-load') == saved_batch
                        status, data = get(upload, True, request, 'synthetic-' + phase)
                        assert status == 200
                        receipts = json.loads(data)['items']
                    expected_conversion = 'uploaded' if phase == 'load' else 'existing'
                    assert [(row['index'], row['status']) for row in receipts] == [(0, expected_conversion), (1, expected_conversion)], receipts
                    if phase == 'load':
                        assert all(row['enabled'] for row in receipts)
                    files = fetch('/v0/management/auth-files')['files']
                    assert len(files) == 2 and {f['name'] for f in files} == {c['filename'] for c in candidates}
                    current_hashes = {c['filename']: digest((root / 'auths' / c['filename']).read_bytes()) for c in candidates}
                    if phase == 'load':
                        converted_hashes = current_hashes
                    else:
                        assert converted_hashes == current_hashes
                    converted = True
                assert not fetch(PREFIX + '/login/accounts')['items']
                assert not fetch(PREFIX + '/login/jobs')['items']
                for resource in ('/settings', '/login/accounts'):
                    status, body, headers = get(PREFIX + resource, True, headers=True, etag='*')
                    assert status == 200 and json.loads(body) is not None and headers.get('Cache-Control') == 'no-store', resource
                hashes = manifest['ui_source_sha256']
                verify_public_assets(hashes, revalidates, lambda path, tag=None: get(path, headers=True, etag=tag))
                if tuple(map(int, manifest['plugin_version'].split('.'))) >= (0, 30, 11):
                    index = '/v0/resource/plugins/credential-ops/index.html'
                    current = f'W/"{hashes["index.html"]}"'
                    for prerequisite, expected in ((current, 412), ('"old-package"', 412), ('*', 304)):
                        status, body, headers = get(index, headers=True, etag=current, if_match=prerequisite)
                        assert status == expected and not body and headers.get('ETag') == current
                phases.append({'phase': phase, 'registered': True, 'effective_enabled': True, 'version': entry['metadata']['version'], 'runtime': runtime_version, 'ui_source_sha256': hashes, 'unauthenticated_status': 401, 'accounts': 0, 'jobs': 0, 'synthetic_conversion_uploaded': converted, **({'synthetic_conversion_rows': len(receipts), 'conversion_result': expected_conversion} if converted else {}), 'scope_verified': quality_scope, 'rule_history_filter': quality_scope, **({'mock_calls':total_calls, 'models':registered_models, 'requested_to_wire':observed} if quality_scope and phase == 'load' else {})})
            report = {'image': HOST, 'network': 'none', 'ui': manifest['ui_version'], 'zip_sha256': digest(archive.read_bytes()), 'phases': phases,
                      'all_public_assets_revalidated': revalidates, 'management_cache_control': 'no-store'}
            if provider_targets:
                report['provider_targets'] = provider_report
            if cleanup:
                report['cleanup'] = cleanup(get, fetch)
            report['container'] = name
            if routing_qa:
                report.update(qa_variant='quality-routing', embedded_login_runtime=False)
            if installed_runtime:
                report.update(runtime_source='existing_local_installation', embedded_login_runtime=False)
            logs = subprocess.run(['docker','logs',name], check=True, capture_output=True)
            assert key.encode() not in logs.stdout + logs.stderr
            report['management_key_absent_from_host_logs'] = True
            output.write_text(json.dumps(report, indent=2) + '\n')
            runtime_check = 'embedded login runtime'
            if routing_qa:
                runtime_check = 'QA build without a login runtime'
            elif installed_runtime:
                runtime_check = 'existing local login runtime metadata'
            print(f'Isolated CPA verified registration, {len(hashes)} embedded assets, authentication, {runtime_check}, and restart.')
        except BaseException:
            # Only this disposable, offline fixture can be inspected on failure.
            diagnostic = subprocess.run(['docker', 'logs', '--tail', '100', name], capture_output=True, text=True)
            output.with_suffix('.diagnostics.log').write_text((diagnostic.stdout + diagnostic.stderr).replace(key, '<redacted>'))
            raise
        finally:
            docker('rm', '-f', name)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('package', type=Path)
    parser.add_argument('output', type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--quality-scope', action='store_true')
    mode.add_argument('--provider-targets', action='store_true')
    args = parser.parse_args()
    check(args.package, args.output, args.quality_scope, args.provider_targets)
