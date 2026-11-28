"""Check configured-provider selection through an isolated, unmodified CPA."""
import http.client
import threading
import hashlib
import json
import shutil
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit


MODEL = 'fixture-shared-alias'
MIXED_MODELS = ('gpt-6.1-sol', 'gpt-6-astra', 'gpt-5.5', 'gpt-6.2-sol')
ANSWERS = {'alpha-1': '11', 'alpha-2': '21', 'beta-1': '31'}
PELICAN_HTML = '''<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pelican bicycle loop</title>
<style>
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#eef4f1;color:#174e4c;font-family:system-ui,sans-serif}
main{width:min(90vw,760px);padding:28px;border-radius:28px;background:#fff;box-shadow:0 18px 60px #174e4c18}
h1{margin:0 0 6px;font-size:clamp(22px,4vw,32px);letter-spacing:-.04em}p{margin:0;color:#54716d;line-height:1.6}
svg{display:block;width:100%;height:auto;margin-top:18px;border-radius:20px;background:#e1f0eb}
.frame{fill:none;stroke:#157d83;stroke-width:8;stroke-linecap:round;stroke-linejoin:round}
.tire{fill:#fff;stroke:#254e55;stroke-width:7}.spokes{stroke:#71948e;stroke-width:2}
.wheel{animation:spin 1.6s linear infinite;transform-box:fill-box;transform-origin:center}
.pedals{animation:spin 1.6s linear infinite;transform-box:fill-box;transform-origin:center}
.rider{animation:bob .8s ease-in-out infinite alternate}.wing{fill:#c8d9ce;stroke:#6e9488;stroke-width:2}
.leg{fill:none;stroke:#ebad49;stroke-width:7;stroke-linecap:round;animation:pedal .8s ease-in-out infinite alternate}
.far-leg{opacity:.6;animation-delay:-.8s}.road{stroke:#9cbbb0;stroke-width:3;stroke-dasharray:24 18;animation:road 1.6s linear infinite}
.cloud{fill:#fff;opacity:.75}.accent{fill:#9ac8b6}.label{font-size:13px;fill:#54716d;letter-spacing:2px}
@keyframes spin{to{transform:rotate(360deg)}}@keyframes bob{to{transform:translateY(-4px)}}
@keyframes pedal{to{transform:translate(8px,-7px)}}@keyframes road{to{stroke-dashoffset:84}}
@media(prefers-reduced-motion:reduce){.wheel,.pedals,.rider,.leg,.road{animation:none}}
</style>
</head>
<body>
<main>
<h1>A little ride by the water</h1>
<p>A long-beaked pelican pedals steadily, with both wheels turning in a seamless loop.</p>
<svg viewBox="0 0 680 430" role="img" aria-labelledby="scene-title scene-desc">
<title id="scene-title">A pelican riding a bicycle</title>
<desc id="scene-desc">Two rotating wheels, a turquoise frame, moving pedals and a white pelican with a long golden beak.</desc>
<path class="cloud" d="M52 91c0-17 23-26 36-13 10-28 54-24 58 6 24-7 40 19 20 31H58c-16-4-18-17-6-24Z"/>
<path class="cloud" d="M489 75c6-19 30-22 43-8 13-21 48-16 51 8 23-3 34 18 15 29H491c-21-4-18-23-2-29Z"/>
<path class="accent" d="M0 334Q95 285 198 329T398 326T680 315V430H0Z"/>
<path class="road" d="M0 373H680"/>
<g transform="translate(218 313)">
<circle class="tire" r="61"/>
<g class="wheel spokes">
<path d="M0-54V54M-54 0H54M-38-38L38 38M-38 38L38-38"/>
<path d="M-20-50L20 50M-50-20L50 20M-50 20L50-20M-20 50L20-50"/>
</g><circle r="7" fill="#254e55"/>
</g>
<g transform="translate(458 313)">
<circle class="tire" r="61"/>
<g class="wheel spokes">
<path d="M0-54V54M-54 0H54M-38-38L38 38M-38 38L38-38"/>
<path d="M-20-50L20 50M-50-20L50 20M-50 20L50-20M-20 50L20-50"/>
</g><circle r="7" fill="#254e55"/>
</g>
<path class="frame" d="M218 313L285 222L336 313ZM285 222H410L336 313M410 222L458 313M408 222L400 192H429M285 222L277 204"/>
<path d="M259 204H293" stroke="#254e55" stroke-width="10" stroke-linecap="round"/>
<g class="rider">
<path class="leg far-leg" d="M307 205L349 246L323 289"/>
<path fill="#fffdf2" stroke="#6e9488" stroke-width="3" d="M250 178Q252 124 301 126Q339 126 353 171L378 185Q358 222 307 224Q268 222 250 178Z"/>
<path class="wing" d="M267 164Q311 146 338 185Q304 206 277 186Z"/>
<path fill="#fffdf2" stroke="#6e9488" stroke-width="3" d="M329 158Q327 101 358 86Q388 74 405 95Q422 117 396 134L375 137L370 180Z"/>
<path fill="#efb54b" stroke="#b6812c" stroke-width="2" d="M399 108L507 126L401 137Q382 127 399 108Z"/>
<path fill="#f6d893" d="M400 126L483 127L401 135Z"/>
<circle cx="385" cy="107" r="4" fill="#243d40"/>
<path class="leg" d="M315 207L292 258L342 293"/>
</g>
<g transform="translate(336 313)"><circle r="17" fill="#254e55"/><g class="pedals"><path d="M-24-12L24 12" stroke="#ebad49" stroke-width="6"/><path d="M-34-12H-14M14 12H34" stroke="#254e55" stroke-width="6"/></g></g>
<text x="340" y="407" text-anchor="middle" class="label">KEEP ON PEDALLING</text>
</svg>
</main>
</body>
</html>'''


class ProviderFixture:
    def __init__(self, root, config):
        self.root = root
        self.calls_path = root / 'provider-calls.jsonl'
        self.calls_path.touch()
        shutil.copyfile(__file__, root / 'provider-fixture.py')
        auth = {'type': 'codex', 'email': 'ordinary@example.test', 'account_id': 'fixture-file', 'disabled': False,
                'access_token': 'fixture-file-only', 'base_url': 'http://127.0.0.1:18887/oauth/v1', 'expired': '2099-01-01T00:00:00Z'}
        (root / 'auths/ordinary.json').write_text(json.dumps(auth))
        kimi = {'type':'kimi', 'email':'second@example.test', 'access_token':'fixture-file-kimi', 'disabled':False,
                'base_url':'http://127.0.0.1:18887/kimi'}
        (root / 'auths/second.json').write_text(json.dumps(kimi))
        self.credential_hashes = self.file_hashes()
        self.initial_files = {name: json.loads((root / 'auths' / name).read_text()) for name in self.credential_hashes}
        config['api-keys'] = {
            'codex': [
                {'name': name, 'base-url': f'http://127.0.0.1:18887/{name}/v1',
                 'headers': {'X-Fixture-Channel': f'channel-{name}'},
                 'models': [{'name': f'{name}-wire-model', 'alias': MODEL,
                             **({'thinking': {'levels': ['low', 'medium', 'high', 'xhigh', 'max']}} if name == 'alpha' else {})},
                            {'name': f'{name}-business', 'alias': f'{name}-business'}] +
                           [{'name': f'{name}-mixed-{i}', 'alias': alias} for i, alias in enumerate(MIXED_MODELS)],
                 'keys': [{'api-key': 'fixture-key-' + key} for key in ANSWERS if key.startswith(name + '-')]}
                for name in ('alpha', 'beta')
            ],
            'openai-compatibility': [{'name': 'Codex', 'base-url': 'http://127.0.0.1:18887/compat/v1',
                       'models': [{'name': 'compat-wire', 'alias': MODEL}], 'keys': [{'api-key': 'fixture-key-compat'}]}],
            'claude': [{'name': 'Other family', 'base-url': 'http://127.0.0.1:18887/claude',
                       'models': [{'name': 'claude-wire', 'alias': MODEL}], 'keys': [{'api-key': 'fixture-key-claude'}]}],
        }
        self.manual_runs = {}
        self.manual_history = {}
        self.long_streams = []
        self.results = []
        self.batches = []
        self.rejected_bindings = 0

    def file_hashes(self):
        return {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in (self.root / 'auths').glob('*.json')}

    def check_files(self):
        current = self.file_hashes()
        if current != self.credential_hashes:
            changes = {}
            for name in set(current) | set(self.credential_hashes):
                if current.get(name) == self.credential_hashes.get(name):
                    continue
                before = self.initial_files.get(name, {})
                after = json.loads((self.root / 'auths' / name).read_text()) if name in current else {}
                changes[name] = sorted(k for k in before.keys() | after.keys() if before.get(k) != after.get(k))
            raise AssertionError(('Synthetic credential files changed', changes))

    def calls(self):
        return [json.loads(line) for line in self.calls_path.read_text().splitlines()]

    def verify(self, phase, get, fetch, docker, container, curl_image, prefix):
        mock = container + '-providers'
        docker('run', '-d', '--pull=never', '--name', mock, '--network', 'container:' + container,
               '--mount', f'type=bind,source={self.root},target=/probe', curl_image, 'python3', '-u', '/probe/provider-fixture.py')
        try:
            from smoke_ui_package import check_backend_connection
            check_backend_connection(phase, get, fetch, prefix)
            def request(path, body, method='POST', expected=(200, 202)):
                status, data = get(prefix + path, True, body, method=method)
                assert status in expected, (path, status, json.loads(data))
                return json.loads(data)

            targets = fetch(prefix + '/targets')['items']
            files = {t['provider']: t for t in targets if t.get('object_type') == 'oauth'}
            assert set(files) == {'codex', 'kimi'}
            file = files['codex']
            assert (file['auth_id'], file['provider']) == ('ordinary.json', 'codex')
            assert file['effective_available'] and file['runtime_status'] == 'active' and file['models']
            configured = [t for t in targets if t.get('is_provider')]
            assert len(configured) == len(ANSWERS) and len(targets) == len(configured) + len(files)
            assert all(t['object_type'] == 'provider' and t['provider_family'] == t['provider'] == 'codex' for t in configured)
            assert not any(f'fixture-key-{suffix}' in json.dumps(targets) for suffix in [*ANSWERS, 'compat', 'claude'])
            full_config = fetch('/v8/management/config/api-keys')
            by_index = {t['auth_index']: t for t in configured}
            routes = {}
            for group in full_config['codex']:
                for key in group['keys']:
                    suffix = key['api-key'].removeprefix('fixture-key-')
                    target = by_index[key['auth_index']]
                    assert target['provider_name'] == group['name'] and target['provider_disable_unit'] == 'route' and MODEL in target['models']
                    routes[suffix] = target
            assert set(routes) == set(ANSWERS)

            def entries(name):
                path = self.root / name
                return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []

            def finished(run_id):
                until = time.monotonic() + 25
                while time.monotonic() < until:
                    row = fetch(prefix + '/runs/detail?id=' + run_id)
                    if row['status'] not in ('queued', 'running', 'cancelling'):
                        return row
                    time.sleep(.1)
                raise AssertionError('Synthetic run did not finish')

            def check_manual_run(key, question_id='logic-candy'):
                source, target, before = 'manual_test', routes[key], len(self.calls())
                long_html = question_id == 'visual-pelican-html'
                expected_answer = PELICAN_HTML if long_html else ANSWERS[key]
                effort = 'max' if phase == 'restart' else 'high'
                accesses = entries('credential-access.jsonl')
                receipt = request('/runs', {'auth_id': target['auth_id'], 'provider': target['provider'], 'models': [MODEL],
                                            'expected_object_type': 'provider', 'expected_auth_index': target['auth_index'],
                                            'samples': 1, 'question_id': question_id, 'judge': {'mode': 'manual'},
                                            'parameters': {'stream': True, 'reasoning_effort': effort}})
                run = finished(receipt['run_id'])
                assert entries('credential-access.jsonl') == accesses, 'Provider manual test touched a file credential endpoint'
                assert run['status'] == 'completed' and run['source'] == source, (run['status'], run.get('error'), run.get('block_reason'))
                sample, = run['samples']
                channel = key.split('-')[0]
                call, = self.calls()[before:]
                stream_fields = {'answer_bytes', 'answer_sha256', 'wire_bytes', 'sse_frames'} if long_html else set()
                assert {k: v for k, v in call.items() if k not in stream_fields} == {'key': key, 'path': f'/{channel}/v1/responses', 'model': channel + '-wire-model',
                                'channel_header': 'channel-' + channel, 'stream': source == 'manual_test',
                                'reasoning_effort': effort}, (target['auth_id'], call)
                if long_html:
                    assert 3 * 1024 <= len(expected_answer.encode()) <= 5 * 1024
                    assert call['answer_bytes'] == len(expected_answer.encode())
                    assert call['answer_sha256'] == hashlib.sha256(expected_answer.encode()).hexdigest()
                    assert call['wire_bytes'] > 256 * 1024 and call['sse_frames'] == len(expected_answer) + 2, call
                    assert sample['evidence']['path'] == 'provider_config_probe', sample['evidence']
                    assert run['action_status'] == 'not_applicable' and not run.get('credential_action'), run
                    assert not entries('config-writes.jsonl') and fetch('/v8/management/config/api-keys') == full_config
                    self.check_files()
                    assert len(self.calls()) == before + 1
                assert sample['execution_status'] == 'completed' and sample['output'].encode() == expected_answer.encode(), {
                    'question_id': question_id, 'execution_status': sample['execution_status'], 'error': sample.get('error'),
                    'reason': sample.get('reason'), 'output_bytes': len(sample['output'].encode()),
                    'expected_bytes': len(expected_answer.encode()), 'action_status': run['action_status'],
                    'credential_action': run.get('credential_action'), 'evidence': sample['evidence'], 'call': call}
                assert not sample.get('comparable') and run['config']['auth_id'] == target['auth_id']
                assert run['config']['parameters']['stream'] and run['config']['judge']['mode'] == 'manual'
                assert run['config']['parameters']['reasoning_effort'] == effort
                if long_html:
                    self.long_streams.append({'phase': phase, 'run_id': run['id'], **{field: call[field] for field in stream_fields},
                                              'evidence_path': sample['evidence']['path'], 'action_status': run['action_status'],
                                              'output_bytes_verified': True, 'upstream_calls': 1, 'config_writes': 0})
                self.manual_runs[run['id']] = {'auth_id': target['auth_id'], 'provider_name': target['provider_name'],
                                               'subject_auth_index': target['auth_index']}
                self.results.append({'phase': phase, 'source': source, **call})

            def rule(**scope):
                return dict(name='Synthetic routing check', target_scope='all_enabled', enabled=True, object_types=['provider'],
                            models=[MODEL], question_id='logic-candy', samples=1, action='observe_only') | scope

            def run_rule(draft, expect_routes, omitted=()):
                start = len(self.calls())
                before = entries('credential-access.jsonl')
                saved = request('/rules', draft)
                receipt = request('/rules/run', {'id': saved['id'], 'revision': saved['revision']})
                if receipt.get('scope_batch_id'):
                    rows = fetch(prefix + '/runs?scope_batch_id=' + receipt['scope_batch_id'])['items']
                    rows = [finished(row['id']) for row in rows]
                else:
                    rows = [finished(receipt['run_id'])]
                calls = self.calls()[start:]
                assert sorted(call['key'] for call in calls) == sorted(expect_routes), (calls, [(r['status'], r.get('error')) for r in rows])
                skipped = [r for r in rows if r['config']['auth_id'] in omitted]
                assert {r['config']['auth_id'] for r in skipped} == set(omitted), (omitted, rows)
                assert all(r.get('skip_detail') or r.get('preflight_detail') or r.get('block_reason') for r in skipped)
                executed = [r for r in rows if r not in skipped]
                assert len(executed) == len(expect_routes) and all(r['status'] == 'completed' for r in executed)
                paths = [r['samples'][0]['evidence']['path'] for r in executed]
                accesses = entries('credential-access.jsonl')[len(before):]
                if 'oauth' in expect_routes:
                    probes = [a for a in accesses if a['path'] == '/v8/management/requests/api-call']
                    assert [a['auth_index'] for a in probes] == [file['auth_index']], accesses
                    for row in executed:
                        expected = 'cpa_management_probe' if row['config']['auth_id'] == file['auth_id'] else 'provider_config_probe'
                        assert row['samples'][0]['evidence']['path'] == expected
                else:
                    assert set(paths) == {'provider_config_probe'} and not accesses, (paths, accesses)
                self.batches.append({'calls': expect_routes, 'paths': paths, 'skipped':list(omitted), 'credential_accesses': accesses})

            if phase == 'load':
                for kinds, counts in [(['oauth'], (2, 0)), (['provider'], (0, 3)), (['oauth', 'provider'], (2, 3))]:
                    preview = request('/rules/scope-preview', rule(object_types=kinds))
                    assert preview['verified'] and (preview['candidates']['oauth'], preview['candidates']['provider']) == counts, preview
                before = self.calls()
                invalid = []
                for family, kind, provider in [('openai-compatibility','openai-compatibility:codex','openai-compatible-codex'),('claude','claude:apikey','claude')]:
                    group, = full_config[family]
                    key, = group['keys']
                    parts = [kind, key['api-key'], group['base-url'], '']
                    if family == 'claude':
                        parts.extend(['',''])
                    expected_id = kind + ':' + hashlib.sha256(chr(0).join(parts).encode()).hexdigest()[:12]
                    invalid.append((expected_id, key['auth_index'], provider, 'provider'))
                    if family == 'openai-compatibility':
                        invalid.append((expected_id, key['auth_index'], 'codex', 'provider'))
                exact = routes['alpha-2']
                invalid.extend([(exact['auth_id'], file['auth_index'], 'codex', 'provider'),
                                (exact['auth_id'], exact['auth_index'], 'codex', 'oauth'),
                                (file['auth_id'], file['auth_index'], 'codex', 'provider')])
                for auth_id, index, provider, kind in invalid:
                    model = file['models'][0] if auth_id == file['auth_id'] else MODEL
                    subject = {'auth_id': auth_id, 'provider': provider, 'models': [model], 'samples': 1, 'question_id': 'logic-candy'}
                    request('/runs', dict(subject, expected_object_type=kind, expected_auth_index=index),
                            expected=(400, 404, 409, 422))
                    if auth_id.startswith(('openai-compatibility:', 'claude:apikey:')):
                        request('/runs', subject, expected=(400, 404, 409, 422))
                    request('/rules', rule(**subject, target_scope='single', target_auth_index=index,
                                          expected_target_object_type=kind, object_types=[kind]), expected=(400, 404, 409, 422))
                assert self.calls() == before and not entries('config-writes.jsonl')
                self.rejected_bindings = len(invalid)
                for key in ('alpha-2', 'beta-1'):
                    check_manual_run(key)
                check_manual_run('alpha-2', 'visual-pelican-html')
                target = files['kimi']
                before = len(self.calls())
                oauth_receipt = request('/runs', {'auth_id':target['auth_id'], 'provider':'kimi', 'expected_object_type':'oauth',
                                      'expected_auth_index':target['auth_index'], 'models':['kimi-k2.5'],
                                      'question_id':'logic-candy', 'samples':1, 'judge':{'mode':'manual'}, 'parameters':{'stream':False}})
                oauth_run = finished(oauth_receipt['run_id'])
                assert oauth_run['status'] == 'completed' and oauth_run['samples'][0]['output'] == '21', oauth_run['status']
                oauth_call, = self.calls()[before:]
                assert oauth_call['key'] == 'oauth-kimi' and oauth_call['path'].endswith('/chat/completions'), oauth_call
                assert oauth_run['samples'][0]['evidence'].get('path') != 'provider_config_probe'
                self.results.append({'source':'manual_test', 'phase':phase, **oauth_call})
                run_rule(rule(target_scope='single', target_group=routes['alpha-1']['provider_group_id']), ['alpha-1','alpha-2'])
                run_rule(rule(target_scope='single', auth_id=exact['auth_id'], provider='codex',
                              expected_target_object_type='provider', target_auth_index=exact['auth_index']), ['alpha-2'])
                run_rule(rule(target_scope='single', auth_id=file['auth_id'], provider='codex', target_auth_index=file['auth_index'],
                              expected_target_object_type='oauth', object_types=['oauth'], models=[file['models'][0]],
                              action='disable_credential'), ['oauth'])
                shared = next(model for model in MIXED_MODELS if model in file['models'])
                run_rule(rule(object_types=['oauth','provider'], models=[shared], upstream_error_actions={'unauthorized':'disable_credential'}),
                         ['oauth', *ANSWERS], omitted=[files['kimi']['auth_id']])
            else:
                check_manual_run('alpha-2', 'visual-pelican-html')
            history = {r['id']: r for r in fetch(prefix + '/runs?limit=100')['items']}
            for run_id, expected in self.manual_runs.items():
                detail = finished(run_id)
                for source in (history[run_id], detail):
                    assert source['source'] == 'manual_test'
                    assert all(source['config'].get(field) == value for field, value in expected.items())
                if detail['config']['question_id'] == 'visual-pelican-html':
                    assert detail['samples'][0]['output'] == PELICAN_HTML
            self.manual_history[phase] = dict(self.manual_runs)
            assert not entries('config-writes.jsonl') and fetch('/v8/management/config/api-keys') == full_config
            self.check_files()
            return {'tested_calls': self.results, 'directory_scopes': self.batches, 'manual_history': self.manual_history,
                    'long_streams': self.long_streams, 'rejected_bindings': self.rejected_bindings, 'credential_hashes_unchanged': True,
                    'upstream_config_unchanged': True}
        finally:
            docker('rm', '-f', mock)


class MockUpstream(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        token = self.headers.get('Authorization', '')
        if token == 'Bearer fixture-file-kimi' and self.path.endswith('/chat/completions'):
            with Path('/probe/provider-calls.jsonl').open('a') as calls:
                print(json.dumps({'key':'oauth-kimi', 'path':self.path, 'model':request['model']}), file=calls)
            if request.get('stream'):
                chunk = {'id':'fixture', 'object':'chat.completion.chunk', 'model':request['model']}
                frames = [json.dumps({**chunk, 'choices':[{'index':0,'delta':{'content':'21'},'finish_reason':None}]}),
                          json.dumps({**chunk, 'choices':[{'index':0,'delta':{},'finish_reason':'stop'}]}), '[DONE]']
                data = ''.join('data: ' + frame + '\n\n' for frame in frames).encode()
                content_type = 'text/event-stream'
            else:
                data = json.dumps({'model':request['model'], 'choices':[
                    {'index':0, 'message':{'role':'assistant','content':'21'}, 'finish_reason':'stop'}]}).encode()
                content_type = 'application/json'
            self.send_response(200)
            self.send_header('Content-Type', content_type)
            self.send_header('Content-Length', str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        key = 'oauth' if token == 'Bearer fixture-file-only' else token.removeprefix('Bearer fixture-key-')
        key = key if key in (*ANSWERS, 'oauth') else 'unexpected'
        answer = '21' if key == 'oauth' else ANSWERS.get(key, '')
        stream = request.get('stream') is True
        prompt = json.dumps(request.get('input'), ensure_ascii=False)
        long_html = '鹈鹕' in prompt and 'HTML' in prompt
        if long_html:
            answer = PELICAN_HTML
        response = {'status': 'completed', 'model': request.get('model'), 'output': [
            {'type': 'message', 'role': 'assistant', 'status': 'completed', 'content': [{'type': 'output_text', 'text': answer}]}]}
        frames = []
        if long_html:
            for text in answer:
                frames.append(json.dumps({'type': 'response.output_text.delta', 'item_id': 'fixture-message', 'output_index': 0,
                                          'content_index': 0, 'delta': text}))
        frames.extend([json.dumps({'type': 'response.completed', 'response': response}), '[DONE]'])
        data = ''.join('data: ' + frame + '\n\n' for frame in frames).encode()
        record = {'path': self.path, 'key': key, 'model': request.get('model'),
                  'channel_header': self.headers.get('X-Fixture-Channel'), 'stream': stream}
        if request.get('reasoning', {}).get('effort'):
            record['reasoning_effort'] = request['reasoning']['effort']
        if long_html:
            record.update({'answer_bytes': len(answer.encode()), 'answer_sha256': hashlib.sha256(answer.encode()).hexdigest(),
                           'wire_bytes': len(data), 'sse_frames': len(frames)})
        with Path('/probe/provider-calls.jsonl').open('a') as calls:
            print(json.dumps(record), file=calls)
        self.send_response(200 if key != 'unexpected' and self.path.endswith('/responses') else 400)
        self.send_header('Content-Type', 'text/event-stream')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)


class AuditManagement(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def forward(self):
        upstream = http.client.HTTPConnection('127.0.0.1', 18379, timeout=10)
        try:
            body = self.rfile.read(int(self.headers.get('Content-Length', 0)))
            marker = Path('/probe/competing-write')
            if self.command == 'PUT' and '/config/api-keys/' in self.path and marker.exists():
                marker.unlink()
                # Append a YAML comment, as an independent operator saving the
                # config would. Its contents stay semantically identical.
                with Path('/probe/config.yaml').open('a') as f:
                    f.write('\n# concurrent fixture edit\n')
            upstream.request(self.command, self.path, body or None, dict(self.headers))
            response = upstream.getresponse()
            payload = response.read()
            path = urlsplit(self.path)
            target = None
            if path.path == '/v8/management/requests/api-call' and self.command == 'POST':
                target = {'auth_index': json.loads(body).get('auth_index')}
            elif path.path == '/v8/management/credentials/download' and self.command == 'GET':
                target = {'name': parse_qs(path.query).get('name', [''])[0]}
            elif path.path.startswith('/v8/management/credentials') and self.command != 'GET':
                target = {}
            if target is not None:
                with Path('/probe/credential-access.jsonl').open('a') as output:
                    print(json.dumps({'path': path.path, 'method': self.command, **target}), file=output)
            if self.command in ('PUT', 'PATCH', 'DELETE') and '/config/' in self.path:
                with Path('/probe/config-writes.jsonl').open('a') as output:
                    print(json.dumps({'method':self.command, 'path':path.path, 'status':response.status,'conditional':bool(self.headers.get('If-Match'))}), file=output)
            self.send_response(response.status)
            for name, value in response.getheaders():
                if name.lower() in ('etag','content-type','content-encoding'):
                    self.send_header(name, value)
            self.send_header('Content-Length', str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
        finally:
            upstream.close()

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = forward


if __name__ == '__main__':
    audit = ThreadingHTTPServer(('127.0.0.1', 18888), AuditManagement)
    threading.Thread(target=audit.serve_forever, daemon=True).start()
    ThreadingHTTPServer(('127.0.0.1', 18887), MockUpstream).serve_forever()
