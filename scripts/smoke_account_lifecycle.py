"""Exercise account and conversion lifecycle through a full, isolated 8318-compatible host."""
import argparse
import base64
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import threading
import time
from urllib.parse import quote
import uuid
import zipfile


PLUGIN = '/v0/management/plugins/credential-ops'
LOGIN = PLUGIN + '/login'
FILES = '/v8/management/credentials'


def check_offline_runtime(request, run_id):
    # CPA and this sidecar share only an isolated loopback interface. Deny the
    # tunnel without logging headers or forwarding any authentication traffic.
    class RefusingProxy(BaseHTTPRequestHandler):
        calls = 0

        def log_message(self, *args):
            pass

        def do_CONNECT(self):
            RefusingProxy.calls += 1
            self.send_error(502)

    results = []
    with ThreadingHTTPServer(('127.0.0.1', 0), RefusingProxy) as proxy:
        thread = threading.Thread(target=proxy.serve_forever, daemon=True)
        thread.start()
        try:
            for action in ('login', 'reset_totp', 'logout_all'):
                entry = dict(email=f'{run_id}-{action}@example.invalid', password='isolated-fixture',
                             totp_secret='JBSWY3DPEHPK3PXP')
                imported = request(LOGIN + '/accounts/import', 'POST', dict(
                    entries=[entry], proxy_url=f'http://127.0.0.1:{proxy.server_port}'))
                account = imported['items'][0]
                before = RefusingProxy.calls
                body = dict(id=account['id'], revision=account['revision'], upload_to_cpa=False)
                path = '/accounts/start'
                if action != 'login':
                    path = '/accounts/security'
                    body.update(action=action, logout_all_devices=False, reauthorize=False)
                command = f'{run_id}-offline-{action}'
                job_id = request(LOGIN + path, 'POST', body, command=command)['id']
                end = time.monotonic() + 40
                while time.monotonic() < end:
                    job = request(LOGIN + '/detail?id=' + job_id)
                    if job['status'] not in ('queued', 'running', 'exchanging', 'cancelling'):
                        break
                    time.sleep(.05)
                assert job['status'] == 'failed' and job.get('error_code'), (action, job['status'], job.get('error_code'))
                assert not any(job.get(k) for k in ('totp_reset', 'devices_logged_out', 'credential_enabled'))
                assert RefusingProxy.calls > before and not request(FILES)['files']
                assert request(LOGIN + path, 'POST', body, command=command)['id'] == job_id
                detail = request(LOGIN + '/accounts/detail?id=' + account['id'])
                assert detail['credentials']['totp_secret'] == entry['totp_secret']
                assert not detail['account'].get('security_pending') and not detail.get('security_recovery')
                logs = request(LOGIN + '/logs?id=' + job_id)
                assert logs['retained_count'] > 0 and logs['entries'][-1]['status'] == 'failed'
                results.append(dict(action=action, account=account['id'], job=job_id, status=job['status'],
                                    code=job['error_code'], stage=job.get('error_stage'), refused_tunnels=RefusingProxy.calls-before,
                                    log_entries=logs['retained_count'], original_seed_preserved=True))
                request(LOGIN + '/jobs', 'DELETE', dict(job_id=job_id, revision=job['revision']))
                request(LOGIN + '/accounts/entry', 'DELETE', dict(id=account['id'], revision=detail['account']['revision']))
                request(LOGIN + '/logs?id=' + job_id, expected=404)
        finally:
            proxy.shutdown()
            thread.join()
    return results


def probe(state, phase):
    key, run_id, jobs = state['key'], state['id'], state['count']
    observations = state.setdefault('checks', [])
    sequence = 0

    def request(path, method='GET', body=None, expected=200, command=None, asynchronous=False):
        nonlocal sequence
        headers = {'Authorization': 'Bearer ' + key}
        payload = None
        if body is not None:
            payload = json.dumps(body).encode()
            headers['Content-Type'] = 'application/json'
        if method != 'GET':
            sequence += 1
            headers['Idempotency-Key'] = command or f'{run_id}-{phase}-{sequence}'
        if asynchronous:
            headers['Prefer'] = 'respond-async'
        conn = http.client.HTTPConnection('127.0.0.1', 18379, timeout=20)
        try:
            conn.request(method, path, payload, headers)
            response = conn.getresponse()
            raw = response.read()
        finally:
            conn.close()
        if response.status != expected:
            try:
                code = json.loads(raw).get('code')
            except (ValueError, AttributeError):
                code = None
            raise AssertionError(f'{method} {path.split("?")[0]} returned {response.status} ({code}), expected {expected}')
        return json.loads(raw) if raw else None

    def batch(path, body, key):
        receipt = request(LOGIN + path, 'POST', body, 202, key, True)
        assert receipt['id'] == key
        end = time.monotonic() + 90
        while time.monotonic() < end:
            receipt = request(LOGIN + '/batches?id=' + key)
            if receipt['status'] not in ('accepted', 'running', 'cancelling'):
                return receipt
            time.sleep(.03)
        raise AssertionError('synthetic batch timed out')

    def check(name, **facts):
        observations.append(dict(check=name, phase=phase, **facts))

    until = time.monotonic() + 45
    while True:
        try:
            entry = next((entry for entry in request('/v8/management/plugins')['plugins']
                          if entry['id'] == 'credential-ops' and entry['registered'] and entry['effective_enabled']), None)
            if entry:
                assert entry['metadata']['version'] == state['version']
                break
        except (OSError, http.client.HTTPException):
            pass
        if time.monotonic() >= until:
            raise AssertionError('native registration timeout')
        time.sleep(.1)

    if phase == 'load':
        cap = request(LOGIN + '/capabilities')
        assert cap['runtime']['runtime_version'] == '2.3.0'
        assert request(LOGIN + '/accounts')['items'] == []
        assert request(LOGIN + '/jobs')['items'] == []
        check('embedded runtime and account security fail before authentication at a loopback-only rejecting proxy',
              rows=check_offline_runtime(request, run_id), credential_writes=0)
        assert request(LOGIN + '/accounts')['items'] == [] and request(LOGIN + '/jobs')['items'] == []
        credentials = [{'email': f'account-{i}-{run_id}@example.invalid', 'password': 'fixture-only',
                        'totp_secret': 'JBSWY3DPEHPK3PXP'} for i in range(3)]
        for entries in ([], [credentials[0], dict(credentials[1], totp_secret='123456')], credentials * 34):
            request(LOGIN + '/accounts/import', 'POST', {'entries': entries}, 400)
        assert request(LOGIN + '/accounts')['items'] == []
        imported = request(LOGIN + '/accounts/import', 'POST', {'entries': credentials}, command=run_id + '-import')
        assert len(imported['items']) == len(credentials)
        assert request(LOGIN + '/accounts/import', 'POST', {'entries': credentials}, command=run_id + '-import') == imported
        request(LOGIN + '/accounts/import', 'POST', {'entries': [credentials[0]]}, 409)
        assert request(LOGIN + '/jobs')['items'] == []
        account = imported['items'][0]
        update = dict(id=account['id'], revision=account['revision'], label='synthetic note',
                      auto_relogin=False, proxy_url='direct')
        denied = request(LOGIN + '/accounts/entry', 'PUT', dict(update, auto_relogin=True), 409)
        assert denied['code'] == 'account_not_linked'
        updated = request(LOGIN + '/accounts/entry', 'PUT', update)
        assert updated['label'] == update['label'] and not updated['auto_relogin']
        request(LOGIN + '/accounts/entry', 'PUT', dict(update, label='stale'), 409)
        settings = request(LOGIN + '/accounts/settings')
        assert not settings['auto_relogin_enabled']
        request(LOGIN + '/accounts/settings', 'PUT', dict(settings, auto_relogin_enabled=True), 400)
        settings = request(LOGIN + '/accounts/settings', 'PUT', dict(settings, login_proxy_url='direct'))
        projected_accounts = request(LOGIN + '/accounts')['items']
        assert all(row['effective_proxy_url'] == 'direct' for row in projected_accounts)
        assert all(row['proxy_source'] == ('account' if row['id'] == account['id'] else 'login_default')
                   for row in projected_accounts)
        inspected = []
        for scope, size in [({'id': account['id']}, 1), ({}, len(credentials))]:
            command = run_id + '-inspection-' + str(size)
            receipt = batch('/accounts/inspect', scope, command)
            assert receipt['status'] == 'completed' and receipt['completed'] == size
            inspected.append(command)
        assert not request(LOGIN + '/jobs')['items']
        state['accounts'] = [row['id'] for row in imported['items']]
        state['inspected'] = inspected
        check('atomic invalid imports, duplicate, same-key import replay, edit conflict, inspect one/all', accounts=len(credentials), jobs=0)

        # All token material is generated here and all host networking is loopback only.
        subjects = []
        for i in range((jobs + 2) // 3):
            acct, uid = f'acct-{run_id}-{i}', f'user-{run_id}-{i}'
            email = f'principal-{i}-{run_id}@example.invalid'
            plan = 'free' if i == 1 else 'plus'
            claims = {'exp': int(time.time()) + 86400, 'email': email, 'https://api.openai.com/auth':
                      {'chatgpt_account_id': acct, 'chatgpt_user_id': uid, 'chatgpt_plan_type': plan}}
            token = 'e30.' + base64.urlsafe_b64encode(json.dumps(claims).encode()).decode().rstrip('=') + '.synthetic'
            subjects.append(dict(platform='openai', type='oauth', name=f'fixture-{i}', credentials={
                'access_token': token, 'id_token': token, 'refresh_token': f'synthetic-{i}', 'account_id': acct,
                'chatgpt_account_id': acct, 'chatgpt_user_id': uid, 'email': email, 'plan_type': plan}))
        source = json.dumps(dict(type='sub2api-data', version=1,
                                 accounts=subjects + [dict(platform='unsupported', type='oauth', credentials={})]))
        preview = request(LOGIN + '/conversion/preview', 'POST', dict(source=source))
        assert all(item['status'] == 'ready' for item in preview['items'][:-1])
        assert preview['items'][-1]['status'] != 'ready' and not request(FILES)['files']
        request(LOGIN + '/conversion/upload', 'POST', dict(source=source, indexes=[len(subjects)]), 400,
                run_id + '-invalid-selection', True)
        policy_indexes = [0, 1] if len(subjects) > 1 else [0]
        excluded = 'free' if len(subjects) > 1 else 'plus'
        settings = request(LOGIN + '/accounts/settings', 'PUT', dict(settings, cpa_upload_excluded_plans=[excluded]))
        policy = batch('/conversion/upload', dict(source=source, indexes=policy_indexes), run_id + '-policy')
        assert policy['status'] == 'failed' and policy['completed'] == len(policy_indexes)
        assert policy['items'][-1]['status'] == 'failed' and policy['items'][-1]['code'] == 'cpa_plan_excluded'
        previous_uploads = {row['index'] for row in policy['items'] if row['status'] == 'uploaded'}
        assert previous_uploads == ({0} if len(subjects) > 1 else set())
        assert len(request(FILES)['files']) == len(previous_uploads)
        settings = request(LOGIN + '/accounts/settings', 'PUT', dict(settings, cpa_upload_excluded_plans=[], login_proxy_url=''))
        check('invalid selection, independent account proxy and upload exclusions',
              processed=policy['completed'], uploaded=len(previous_uploads), failed_index=policy_indexes[-1],
              failed_code='cpa_plan_excluded', default_proxy_reset=True, exclusions_reset=True)
        selection = dict(source=source, indexes=list(range(len(subjects))))
        receipt = batch('/conversion/upload', selection, run_id + '-upload')
        assert receipt['status'] == 'completed' and all(
            item['status'] == ('existing' if item['index'] in previous_uploads else 'uploaded') for item in receipt['items'])
        again = batch('/conversion/upload', selection, run_id + '-upload')
        assert again == receipt
        duplicate = batch('/conversion/upload', dict(source=source, indexes=[0]), run_id + '-duplicate')
        assert duplicate['items'][0]['status'] == 'existing'
        tasks = request(PLUGIN + '/tasks?domain=accounts&kind=conversion&limit=30')
        match = next(row for row in tasks['items'] if row['progress']['succeeded'] == len(subjects))
        page = request(PLUGIN + '/tasks/detail?ref=' + quote(match['ref'], safe='') + '&result_limit=1')
        assert page['result_page']['total'] == len(subjects) and len(page['result_page']['items']) == 1
        state['files'] = sorted(row['name'] for row in request(FILES)['files'])
        assert len(state['files']) == len(subjects)
        check('preview mixed, upload selected, original receipt, duplicate, paginated detail', credentials=len(subjects), preview_writes=0)

        targets = sorted(request(LOGIN + '/targets')['items'], key=lambda row: row['auth_id'])
        assert len(targets) == len(subjects)
        ids = []
        begin = time.monotonic()
        for i in range(jobs):
            target = targets[i // 3]
            intent = dict(consumer_plugin='credential-ops', method='browser', intent='reauthorize',
                          target_auth_id=target['auth_id'], expected_identity_version=target['identity_version'])
            command = f'{run_id}-browser-{i}'
            v = request(LOGIN + '/start', 'POST', intent, command=command)
            assert v['status'] == 'waiting_browser' and v['id'] not in ids
            if i == 0:
                assert request(LOGIN + '/start', 'POST', intent, command=command)['id'] == v['id']
            ids.append(v['id'])
            if i + 1 != jobs:
                assert request(LOGIN + '/cancel', 'POST', {'job_id': v['id']})['status'] == 'cancelled'
        state['jobs'] = ids
        check('browser grant awaiting manual input, cancel, duplicate original command',
              jobs=jobs, cancelled=jobs - 1, left_waiting=1, elapsed_seconds=round(time.monotonic()-begin, 3))
    else:
        accounts = request(LOGIN + '/accounts')['items']
        assert sorted(row['id'] for row in accounts) == sorted(state['accounts'])
        assert any(row['label'] == 'synthetic note' and not row['auto_relogin'] for row in accounts)
        assert all(request(LOGIN + '/batches?id=' + key)['status'] == 'completed' for key in state['inspected'])
        assert request(LOGIN + '/batches?id=' + run_id + '-upload')['status'] == 'completed'
        old, waiting = state['jobs'][0], state['jobs'][-1]
        assert request(LOGIN + '/detail?id=' + waiting)['status'] == 'interrupted'
        snapshot_start = time.monotonic()
        recent = request(LOGIN + '/jobs?limit=200')
        elapsed = round(1000 * (time.monotonic() - snapshot_start), 1)
        old_ref = 'account_job:' + old
        if jobs > 200:
            assert recent['has_more'] and old not in [v['id'] for v in recent['items']]
        found = set()
        cursor = ''
        for _ in range(jobs + 1):
            page = request(PLUGIN + '/tasks?domain=accounts&kind=login&limit=30' + ('&cursor=' + quote(cursor, safe='') if cursor else ''))
            new = {row['ref'] for row in page['items']}
            assert not found.intersection(new)
            found.update(new)
            if not page['has_more']:
                break
            cursor = page['next_cursor']
        assert len(found) == jobs and old_ref in found
        detail = request(PLUGIN + '/tasks/detail?ref=' + quote(old_ref, safe=''))
        assert detail['id'] == old and detail['href'] == '#login?job=' + old
        assert detail['status'] == 'cancelled' and detail['progress'] == {
            'completed': 1, 'total': 1, 'succeeded': 0, 'cancelled': 1, 'failed': 0, 'unknown': 0}
        assert request(LOGIN + '/logs?id=' + old)['retained_count'] > 0
        check('same volume after SIGKILL, old receipts and deep link', job_count=jobs,
              legacy_window=len(recent['items']), legacy_query_ms=elapsed, job_pages=(jobs + 29)//30,
              confirmed_cancelled=detail['progress']['cancelled'], false_failures=detail['progress']['failed'])
        for id in state['jobs']:
            job = request(LOGIN + '/detail?id=' + id)
            assert job['can_delete']
            request(LOGIN + '/jobs', 'DELETE', {'job_id': id, 'revision': job['revision']})
        for suffix in ('/detail?id=', '/logs?id='):
            request(LOGIN + suffix + old, expected=404)
        request(PLUGIN + '/tasks/detail?ref=' + quote(old_ref, safe=''), expected=404)
        assert request(LOGIN + '/commands?id=' + run_id + '-browser-0')['status'] == 'expired'
        assert not request(PLUGIN + '/tasks?domain=accounts&kind=login&limit=1')['items']
        assert len(request(LOGIN + '/accounts')['items']) == len(accounts)
        assert sorted(row['name'] for row in request(FILES)['files']) == state['files']
        check('delete job removes visible details, logs, task and command result; accounts and credentials preserved',
              deleted_jobs=jobs, accounts=len(accounts), credentials=len(state['files']))
        for row in accounts:
            request(LOGIN + '/accounts/entry', 'DELETE', dict(id=row['id'], revision=row['revision']))
        assert not request(LOGIN + '/accounts')['items']
        for filename in state['files']:
            request(FILES + '?name=' + quote(filename, safe=''), 'DELETE')
        assert not request(FILES)['files']
        check('cleanup via public account and CPA credential APIs', accounts=0, credentials=0, login_jobs=0)
    return state


def main():
    from host_8318_baseline import inspect_image, load_baseline, verify_package
    from smoke_ui_package import CURL, docker
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('package', type=Path)
    parser.add_argument('report', type=Path)
    parser.add_argument('--jobs', type=int, default=201)
    args = parser.parse_args()
    if not __debug__ or not 3 <= args.jobs <= 201:
        parser.error('Assertions must be enabled; supply 3 to 201 synthetic jobs')
    manifest = json.loads((args.package / 'build-manifest.json').read_bytes())
    baseline = load_baseline()
    verify_package(manifest, baseline)
    image_id = inspect_image(baseline, docker)
    run_id = 'mq-accounts-' + uuid.uuid4().hex[:12]
    state = dict(id=run_id, count=args.jobs, key=secrets.token_urlsafe(32), version=manifest['plugin_version'])
    with tempfile.TemporaryDirectory(prefix=run_id) as folder:
        root = Path(folder)
        for name in ('auths', 'plugins', 'data'):
            (root / name).mkdir()
        with zipfile.ZipFile(next(args.package.glob('*.zip'))) as archive:
            library = archive.read('credential-ops.so')
        assert hashlib.sha256(library).hexdigest() == manifest['checksums']['credential-ops.so']
        (root / 'plugins/credential-ops.so').write_bytes(library)
        config = {'config-version': 8, 'server': {'host': '127.0.0.1', 'port': 18379, 'discovery': {'enabled': False},
                  'kv-store': {'path': '/probe/kv.db'}}, 'management': {'secret-key': state['key'],
                  'disable-control-panel': True, 'disable-auto-update-panel': True}, 'oauth': {'auth-dir': '/probe/auths'},
                  'plugins': {'enabled': True, 'dir': '/probe/plugins', 'configs': {'credential-ops':
                  {'enabled': True, 'data_dir': '/probe/data', 'scheduling_enabled': False}}}}
        (root / 'config.yaml').write_text(json.dumps(config))
        docker('run', '-d', '--pull=never', '--platform', 'linux/amd64', '--network', 'none', '--name', run_id,
               '--user', f'{os.getuid()}:{os.getgid()}', '-e', 'CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:18379',
               '--mount', f'type=bind,source={root},target=/probe', baseline['image'], './CLIProxyAPI',
               '--config', '/probe/config.yaml', '--standalone', '--local-model')
        try:
            for phase in ('load', 'recovery'):
                if phase == 'recovery':
                    docker('kill', run_id)
                    docker('start', run_id)
                result = subprocess.run(['docker', 'run', '--rm', '-i', '--pull=never', '--network', 'container:' + run_id,
                    '--mount', f'type=bind,source={Path(__file__).resolve()},target=/probe.py,readonly',
                    CURL, 'python3', '/probe.py', '--inside', phase], input=json.dumps(state).encode(), stdout=subprocess.PIPE, check=True)
                state = json.loads(result.stdout)
        finally:
            docker('rm', '-f', run_id)
    report = dict(run_id=run_id, host=baseline['image'], image_id=image_id, plugin=manifest['plugin_version'],
                  library_sha256=manifest['checksums']['credential-ops.so'], network='none', external_calls=0,
                  killed_and_restarted=True, checks=state['checks'], container_removed=True, temporary_volume_removed=True,
                  synthetic_inventory=dict(accounts=state['accounts'], jobs=state['jobs'], credentials=state['files'],
                      batches=state['inspected'] + [run_id + suffix for suffix in ('-policy', '-upload', '-duplicate')]))
    args.report.write_text(json.dumps(report, indent=2) + '\n')
    print(args.report)


if __name__ == '__main__':
    if len(sys.argv) == 3 and sys.argv[1] == '--inside':
        assert __debug__
        print(json.dumps(probe(json.load(sys.stdin), sys.argv[2])))
    else:
        main()
