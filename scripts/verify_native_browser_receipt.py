"""Exercise a browser against the packaged UI and SDK on a disposable, offline 8318 host."""
import argparse
import hashlib
import json
import os
import secrets
import shutil
import subprocess
import tempfile
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread

from host_8318_baseline import inspect_image, load_baseline, verify_package
from smoke_ui_package import CURL, PREFIX

RESOURCE = '/v0/resource/plugins/credential-ops/'
# The gate lets the browser close after real admission, before the fake model replies.
UPSTREAM = """
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from pathlib import Path
import json,time
class Fake(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def do_POST(self):
        data=json.loads(self.rfile.read(int(self.headers['content-length'])))
        if self.headers.get('authorization') != 'Bearer offline' or data['model']!='k2.5':
            self.send_error(400); return
        with open('/probe/calls','a') as f: print(data['model'],file=f)
        gate = '/probe/release-cancel' if len(Path('/probe/calls').read_text().splitlines()) == 4 else '/probe/release'
        until=time.monotonic()+40
        while not Path(gate).exists() and time.monotonic()<until: time.sleep(.03)
        msg={'role':'assistant','content':'21'}
        choice={'index':0,'finish_reason':'stop'}
        if data.get('stream'):
            payload={'id':'offline','object':'chat.completion.chunk','model':data['model'],'choices':[dict(choice,delta=msg)]}
            body=('data: '+json.dumps(payload)+'\\n\\ndata: [DONE]\\n\\n').encode()
            mime='text/event-stream'
        else:
            response={'model':data['model'],'choices':[dict(choice,message=msg)]}
            usage=Path('/probe/reported-usage.json')
            if usage.exists(): response['usage']=json.loads(usage.read_text())
            body=json.dumps(response).encode()
            mime='application/json'
        self.send_response(200);self.send_header('Content-Type',mime);self.send_header('Content-Length',str(len(body)));self.end_headers();self.wfile.write(body)
ThreadingHTTPServer(('127.0.0.1',18887),Fake).serve_forever()
"""


def docker(*args, data=None):
    return subprocess.run(['docker', *args], input=data, capture_output=True, check=True, timeout=40).stdout


def check_spent_day_upgrade(package, name, root, fetch):
    """Exercise the old daily ceiling and upgrade the stopped fixture on the same volume."""
    def api(path, method='GET', payload=None):
        encoded = json.dumps(payload).encode() if payload is not None else None
        status, _, body = fetch(PREFIX + path, method, encoded)
        assert status in (200, 202), (path, status)
        return json.loads(body)

    def manual(command):
        receipt = api('/runs', 'POST', {'auth_id': 'offline.json', 'provider': 'kimi',
                      'models': ['kimi-k2.5'], 'question_id': 'logic-candy', 'samples': 1,
                      'judge': {'mode': 'manual'}, 'parameters': {'stream': False}, 'idempotency_key': command})
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            run = api('/runs/detail?id=' + receipt['run_id'])
            if run['status'] not in ('queued', 'running'):
                return run
            time.sleep(.05)
        raise AssertionError('Old-package manual check did not finish')

    settings = api('/settings')
    assert settings['daily_tokens'] == 2048
    fake_usage = {'prompt_tokens': 1_001_994, 'completion_tokens': 1, 'total_tokens': 1_001_995}
    (root / 'reported-usage.json').write_text(json.dumps(fake_usage))
    (root / 'release').touch()
    first = manual('old-spent-day-first')
    assert first['status'] == 'completed' and first['samples'][0]['execution_status'] == 'completed', first['status']
    assert first['samples'][0]['usage']['total_tokens'] == fake_usage['total_tokens']
    legacy = {k: v for k, v in settings.items() if k != 'capabilities'}
    legacy['daily_tokens'] = 1
    assert api('/settings', 'PUT', legacy)['daily_tokens'] == 1
    failed = manual('old-spent-day-blocked')
    assert failed['status'] == 'failed' and failed['error'] == 'token_budget_exhausted'
    day = api('/metrics')['budget']
    assert day['calls'] == 1 and day['reserved_tokens'] == 2048 and day['known_tokens'] == fake_usage['total_tokens']
    assert (root / 'calls').read_text().splitlines() == ['k2.5']
    docker('stop', '--time', '10', name)
    shutil.copyfile(package / 'credential-ops.so', root / 'plugins/credential-ops.so')
    (root / 'release').unlink()
    (root / 'reported-usage.json').unlink()
    (root / 'calls').rename(root / 'old-upstream-calls')
    docker('start', name)
    deadline = time.monotonic() + 35
    while time.monotonic() < deadline:
        try:
            if api('/connection')['state'] == 'ready':
                break
        except (AssertionError, subprocess.CalledProcessError):
            pass
        time.sleep(.1)
    else:
        raise AssertionError('Upgraded plugin did not restore its connection')
    expected = {k: v for k, v in settings.items() if k != 'daily_tokens'}
    current = api('/settings')
    assert current == expected, ('Settings changed on upgrade', sorted(k for k in set(current) | set(expected) if current.get(k) != expected.get(k)))
    assert api('/settings', 'PUT', legacy) == expected
    assert api('/metrics')['budget'] == day
    assert api('/runs/detail?id=' + failed['id'])['error'] == 'token_budget_exhausted'
    assert api('/runs/history', 'DELETE')['deleted'] == 2
    assert api('/metrics')['budget'] == day
    return {'prior_ledger': day, 'legacy_setting': 1, 'old_failure': failed['error'],
            'old_upstream_requests': 1, 'old_error_preserved_on_upgrade': True,
            'old_limit_ignored_on_write': True, 'other_settings_preserved': True}


def check(package, output, upgrade_from=None):
    baseline = load_baseline()
    manifest = json.loads((package/'build-manifest.json').read_bytes())
    verify_package(manifest, baseline)
    image = inspect_image(baseline, docker)
    name = 'mq-browser-' + uuid.uuid4().hex[:10]
    client = name + '-fixture'
    key = secrets.token_urlsafe(32)
    digest = hashlib.sha256((package/'credential-ops.so').read_bytes()).hexdigest()
    assert digest == manifest['checksums']['credential-ops.so']
    report = {'run_id': name, 'host': baseline['host_version'], 'plugin_version': manifest['plugin_version'],
              'library_sha256': digest, 'network': 'none', 'external_calls': 0}
    with tempfile.TemporaryDirectory(prefix=name) as tmp:
        root = Path(tmp)
        for subdir in ('auth', 'plugins', 'data'):
            (root/subdir).mkdir()
        mount = 'type=bind,source=' + tmp + ',target=/probe'
        owner = f'{os.getuid()}:{os.getgid()}'
        initial_package = upgrade_from or package
        if upgrade_from:
            old = json.loads((upgrade_from / 'build-manifest.json').read_bytes())
            verify_package(old, baseline)
            assert hashlib.sha256((upgrade_from / 'credential-ops.so').read_bytes()).hexdigest() == old['checksums']['credential-ops.so']
        shutil.copyfile(initial_package/'credential-ops.so', root/'plugins/credential-ops.so')
        (root/'fake.py').write_text(UPSTREAM)
        (root/'auth/offline.json').write_text(json.dumps({'type': 'kimi', 'access_token': 'offline', 'base_url': 'http://127.0.0.1:18887'}))
        (root/'synthetic-header').write_text('Authorization: Bearer ' + key + '\n')
        (root/'synthetic-header').chmod(0o600)
        config = {'config-version': 8, 'server': {'host':'127.0.0.1','port':18379,'discovery':{'enabled':False},'kv-store':{'path':'/probe/kv.db'}},
                  'management': {'secret-key':key,'disable-control-panel':True,'disable-auto-update-panel':True}, 'oauth':{'auth-dir':'/probe/auth'},
                  'plugins':{'enabled':True,'dir':'/probe/plugins','configs':{'credential-ops':{'enabled':True,'data_dir':'/probe/data','scheduling_enabled':False}}}}
        if upgrade_from:
            config['plugins']['configs']['credential-ops']['daily_tokens'] = 2048
        (root/'config.yaml').write_text(json.dumps(config))

        def fetch(route, method='GET', payload=None, authenticated=True):
            args = ['exec','-i',client,'curl','-qsS','--max-time','12','--noproxy','*','-D','-','-X',method]
            if authenticated:
                args += ['-H','@/probe/synthetic-header']
            if payload:
                args += ['-H','Content-Type: application/json','--data-binary','@-']
            raw = docker(*args, 'http://127.0.0.1:18379'+route, data=payload)
            headers, body = raw.split(b'\r\n\r\n',1)
            lines = headers.decode('latin1').split('\r\n')
            return int(lines[0].split()[1]), dict(line.split(': ',1) for line in lines[1:]), body

        # Relay real bytes out of the container's loopback-only network. Drop one
        # *completed admission response* and keep the host receipt for comparison.
        class Relay(BaseHTTPRequestHandler):
            def log_message(self,*args): pass
            def forward(self):
                if not self.path.startswith((RESOURCE, PREFIX+'/')):
                    self.send_error(404)
                    return
                try:
                    length = int(self.headers.get('Content-Length',0))
                    authenticated = self.headers.get('Authorization') == 'Bearer ' + key
                    payload = self.rfile.read(length)
                    status, headers, body = fetch(self.path, self.command, payload, authenticated)
                    if self.command == 'POST' and self.path == PREFIX+'/runs':
                        assert status == 202
                        admissions.append(json.loads(body)['run_id'])
                        if len(admissions) == 1:
                            manual_config.update(json.loads(payload))
                            (root/'accepted').write_text(admissions[0])
                            self.close_connection = True
                            return
                    self.send_response(status)
                    for k,v in headers.items():
                        if k.lower() in ('content-type','etag','cache-control','content-security-policy','x-content-type-options'):
                            self.send_header(k,v)
                    self.send_header('Content-Length',str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                except (BrokenPipeError, ConnectionResetError):
                    pass
            do_GET = do_POST = do_PUT = do_DELETE = forward

        admissions = []
        manual_config = {}
        class BrowserRelayServer(ThreadingHTTPServer):
            # Chrome requests the packaged ES modules in parallel on each new tab.
            request_queue_size = 64

        server = BrowserRelayServer(('127.0.0.1',0), Relay)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            docker('run','-d','--name',client,'--pull=never','--network','none','--user',owner,'--mount',mount,CURL,'python3','-u','/probe/fake.py')
            docker('run','-d','--name',name,'--pull=never','--network','container:'+client,'--platform','linux/amd64',
                   '--mount',mount,'--user',owner,'-e','CREDENTIAL_OPS_CPA_URL=http://127.0.0.1:18379',image,'./CLIProxyAPI','--config','/probe/config.yaml','--standalone','--local-model')
            deadline=time.monotonic()+30
            while time.monotonic()<deadline:
                try:
                    status,_,body=fetch(PREFIX+'/connection')
                    if status==200: break
                except subprocess.CalledProcessError: pass
                time.sleep(.1)
            else: raise RuntimeError('fixture plugin did not start')
            initial=json.loads(body)
            assert fetch(PREFIX+'/connection','PUT',json.dumps({'mode':'configure','revision':initial['revision']}).encode())[0]==200
            if upgrade_from:
                report['spent_day_upgrade'] = check_spent_day_upgrade(package, name, root, fetch)
                report['spent_day_upgrade']['previous_plugin'] = old['plugin_version']
            driver=Path(__file__).with_name('verify_native_browser_receipt.cjs')
            origin='http://127.0.0.1:'+str(server.server_port)
            response=subprocess.run(['node',str(driver),origin,tmp],input=key,text=True,capture_output=True,timeout=90)
            if response.returncode:
                raise RuntimeError(response.stderr.replace(key,'[redacted]'))
            report.update(json.loads(response.stdout))
            assert admissions==[report['run_id_from_browser']]
            history=json.loads(fetch(PREFIX+'/runs?source=manual_test')[2])
            assert history['total']==1 and history['items'][0]['id']==admissions[0]
            deadline=time.monotonic()+30
            while time.monotonic()<deadline:
                detail=json.loads(fetch(PREFIX+'/runs/detail?id='+admissions[0])[2])
                if detail['status'] not in ('queued','running'): break
                time.sleep(.1)
            assert detail['status']=='completed' and len(detail['samples'])==1, detail
            assert detail['samples'][0]['execution_status']=='completed' and detail['samples'][0]['output']=='21'
            assert (root/'calls').read_text().splitlines()==['k2.5','k2.5']
            def send(path, method, payload):
                return fetch(PREFIX+path, method, json.dumps(payload).encode())

            # A saved draft carries configuration only. Listing, loading, and
            # removing the preset must not admit an additional model call.
            assert json.loads(fetch(PREFIX+'/presets')[2])['total'] == 0
            status, _, body = send('/presets','POST',{'name':name,'config':manual_config})
            assert status == 200
            preset = json.loads(body)
            assert preset['config']['models']==manual_config['models'] and not preset['config'].get('idempotency_key')
            assert json.loads(fetch(PREFIX+'/presets')[2])['items'][0]['id']==preset['id']
            assert send('/presets','DELETE',{'id':preset['id']})[0]==200
            assert json.loads(fetch(PREFIX+'/presets')[2])['total']==0
            assert len((root/'calls').read_text().splitlines())==2
            report['preset'] = {'id':preset['id'],'listed_and_removed':True,'additional_calls':0}

            # Keep the second sample in the official SDK call while cancelling.
            # The third planned sample must never reach the upstream.
            config = dict(manual_config, samples=3, idempotency_key=name+'-cancel')
            status, _, body = send('/runs', 'POST', config)
            assert status == 202
            cancelled = json.loads(body)['run_id']
            until = time.monotonic()+25
            while len((root/'calls').read_text().splitlines()) < 4 and time.monotonic() < until:
                time.sleep(.03)
            assert len((root/'calls').read_text().splitlines()) == 4
            assert send('/runs/cancel', 'POST', {'id':cancelled})[0] == 200
            (root/'release-cancel').touch()
            until = time.monotonic()+20
            while time.monotonic() < until:
                stopped = json.loads(fetch(PREFIX+'/runs/detail?id='+cancelled)[2])
                if stopped['status']=='cancelled':
                    break
                time.sleep(.05)
            statuses = [s['execution_status'] for s in stopped['samples']]
            assert stopped['status']=='cancelled' and statuses==['completed','cancelled'], statuses
            assert len((root/'calls').read_text().splitlines())==4
            ref = '/tasks/detail?ref=quality_run:'+cancelled
            task = json.loads(fetch(PREFIX+ref)[2])
            progress = task['progress']
            assert (progress['completed'],progress['succeeded'],progress['failed'],progress.get('cancelled'))==(2,1,0,1), progress
            assert send('/runs/review','POST',{'id':cancelled,'sample_index':0,'verdict':'correct','note':'offline manual review'})[0]==200
            reviewed = json.loads(fetch(PREFIX+ref)[2])
            assert reviewed['quality']=={'correct':1,'incorrect':0,'unknown':1}
            assert send('/runs','DELETE',{'id':cancelled})[0]==200
            assert fetch(PREFIX+ref)[0]==404 and fetch(PREFIX+'/runs/detail?id='+cancelled)[0]==404
            assert send('/runs','POST',config)[0]==410 and len((root/'calls').read_text().splitlines())==4
            report['manual_cancel'] = {'run':cancelled,'sample_statuses':statuses,'progress':progress,
                'review':reviewed['quality'],'single_delete_detail_http':404,'replayed_command_http':410}
            status,_,body=fetch(PREFIX+'/runs/history','DELETE')
            assert status==200 and json.loads(body)['deleted']==1
            assert fetch(PREFIX+'/runs/detail?id='+admissions[0])[0]==404
            assert json.loads(fetch(PREFIX+'/tasks')[2])['counts']['total']==0
            assert fetch('/v8/management/credentials?name=offline.json','DELETE')[0]==200
            assert not (root/'auth/offline.json').exists()
            if upgrade_from:
                after = json.loads(fetch(PREFIX+'/metrics')[2])['budget']
                before = report['spent_day_upgrade']['prior_ledger']
                assert after['calls'] == before['calls'] + 4
                assert after['reserved_tokens'] == before['reserved_tokens'] + 3 * 2048 + 1024
                assert after['day'] == before['day']
                report['spent_day_upgrade']['final_ledger'] = after
            report.update(real_accepted_manual=2,manual_model_calls=3,rule_model_calls=1,completed_samples=3,
                          history_after_cleanup=0,credentials_after_cleanup=0)
        finally:
            (root/'release').touch()
            (root/'release-cancel').touch()
            server.shutdown()
            server.server_close()
            thread.join()
            for container in (name,client): subprocess.run(['docker','rm','-f',container],capture_output=True)
    assert not Path(tmp).exists()
    assert not docker('ps','-aq','--filter','name='+name).strip()
    report.update(removed_containers=True,removed_volume=True)
    output.write_text(json.dumps(report,indent=2)+'\n')


if __name__=='__main__':
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('package',type=Path)
    p.add_argument('output',type=Path)
    p.add_argument('--upgrade-from', type=Path, help='Start the isolated host with a previous full package that enforces daily_tokens')
    args=p.parse_args()
    check(args.package,args.output,args.upgrade_from)
