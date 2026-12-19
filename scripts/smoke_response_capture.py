"""Verify sample-scoped response retention with a packaged plugin and an isolated CPA."""
import argparse
import hashlib
import json
import shutil
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlencode

from smoke_provider_targets import AuditManagement


ALIAS = 'gpt-6.1-sol'
KEY = 'fixture-only-response-route'
PRIVATE = ('fixture-summary-private', 'fixture-encrypted-private')
CREATED = 'data: {"type":"response.created","response":{"id":"resp_demo","model":"wire","status":"in_progress"}}\n\n'
MESSAGE = ('{"id":"msg_demo","type":"message","role":"assistant","status":"completed",'
           '"phase":"final_answer","content":[{"type":"output_text","text":"21"}]}')
ITEM = 'data: {"type":"response.output_item.done","response_id":"resp_demo","output_index":0,"item":' + MESSAGE + '}\n\n'
TERMINAL = ('data: {"type":"response.completed","response":{"id":"resp_demo","model":"wire","status":"completed",'
            '"error":null,"incomplete_details":null,"output":[],"usage":{"input_tokens":26,"output_tokens":70,"total_tokens":96}}}\n\n')
DONE = 'data: [DONE]\n\n'
# The first sample looks correct but has no authoritative response.completed.
# The second uses the same synthetic bytes as the independent CPA replay.
INCOMPLETE = (CREATED + 'event: response.output_item.done\n' + ITEM + DONE).replace('\n', '\r\n')
RECOVERED = CREATED + ITEM + TERMINAL + DONE
REASONING = {'id': 'rs_fixture', 'type': 'reasoning', 'summary': [{'type': 'summary_text', 'text': PRIVATE[0]}],
             'encrypted_content': PRIVATE[1]}
MASKED = CREATED + TERMINAL.replace('"output":[]', '"output":[' + json.dumps(REASONING) + ',' + MESSAGE + ']') + DONE
RESPONSES = (INCOMPLETE, RECOVERED, MASKED)


class CaptureUpstream(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if (self.path != '/v1/responses' or self.headers.get('Authorization') != 'Bearer ' + KEY
                or payload.get('model') != 'wire' or not payload.get('stream')
                or payload.get('reasoning', {}).get('effort') != 'high' or payload.get('max_output_tokens') != 4096):
            self.send_error(400)
            return
        # Only a single worker executes the two scheduled samples, then the manual one.
        calls = Path('/probe/response-calls')
        index = len(calls.read_bytes())
        with calls.open('ab') as out:
            out.write(b'+')
        if index >= len(RESPONSES):
            self.send_error(409)
            return
        body = RESPONSES[index].encode()
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream')
        self.send_header('X-Fixture-Private', 'fixture-header-private')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class CaptureFixture:
    def __init__(self, root, config):
        self.root = root
        self.calls = root / 'response-calls'
        self.calls.touch()
        for script in (Path(__file__), Path(__file__).with_name('smoke_provider_targets.py')):
            shutil.copyfile(script, root / script.name)
        config['plugins']['configs']['credential-ops']['workers'] = 1
        config['api-keys'] = {'codex': [{
            'name': 'Offline response fixture', 'base-url': 'http://127.0.0.1:18887/v1',
            'models': [{'name': 'wire', 'alias': ALIAS, 'thinking': {'levels': ['high']}}],
            'keys': [{'api-key': KEY}]}]}

    def verify(self, phase, get, fetch, docker, container, curl_image, prefix):
        from smoke_ui_package import check_backend_connection
        mock = container + '-responses'
        docker('run', '-d', '--pull=never', '--name', mock, '--network', 'container:' + container,
               '--mount', f'type=bind,source={self.root},target=/probe', curl_image,
               'python3', '-u', '/probe/smoke_response_capture.py', '--serve')
        try:
            check_backend_connection(phase, get, fetch, prefix)
            return self.check_samples(phase, get, fetch, prefix)
        finally:
            docker('rm', '-f', mock)

    def check_samples(self, phase, get, fetch, prefix):
        def request(path, data=None, method='POST'):
            status, raw = get(prefix + path, True, data, method=method)
            assert status in (200, 202), (path, status)
            return json.loads(raw)

        def finished(run_id):
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                run = fetch(prefix + '/runs/detail?id=' + run_id)
                if run.get('completed_at') and not run['action_status'].endswith('_pending'):
                    assert run['status'] == 'completed', (run['status'], run.get('error'))
                    return run
                time.sleep(.1)
            raise AssertionError('Isolated sample did not complete')

        def path(run_id, ref):
            return prefix + '/runs/response?' + urlencode({'id': run_id, 'ref': ref})

        params = {'models': [ALIAS], 'question_id': 'logic-candy',
                  'parameters': {'stream': True, 'max_tokens': 4096, 'reasoning_effort': 'high'}}
        if phase == 'load':
            target, = fetch(prefix + '/targets')['items']
            assert target['is_provider'] and ALIAS in target['models']
            rule = request('/rules', dict(params, name='Synthetic responses', enabled=True, object_types=['provider'],
                                          target_scope='all_enabled', samples=2, action='observe_only'))
            receipt = request('/rules/run', {'id': rule['id'], 'revision': rule['revision']})
            assert receipt['count'] == 1 and receipt['skipped'] == 0
            row, = fetch(prefix + '/runs?scope_batch_id=' + receipt['scope_batch_id'])['items']
            self.quality_id = row['id']
        quality = finished(self.quality_id)
        assert quality['source'] == 'scheduled_probe' and not quality.get('credential_action')
        missing, recovered = quality['samples']
        assert (missing['execution_status'], missing['quality_verdict'], missing['output']) == ('incomplete', 'unknown', '')
        assert not missing.get('upstream_condition') and missing['response_capture']['diagnostic']
        assert (recovered['execution_status'], recovered['quality_verdict'], recovered['output']) == ('completed', 'correct', '21')
        assert recovered['usage'] == {'input_tokens': 26, 'output_tokens': 70, 'total_tokens': 96}
        if phase == 'load':
            receipt = request('/runs', dict(params, auth_id=target['auth_id'], provider='codex', samples=1,
                                             expected_auth_index=target['auth_index'], expected_object_type='provider',
                                             judge={'mode': 'manual'}))
            self.manual_id = receipt['run_id']
        manual = finished(self.manual_id)
        masked, = manual['samples']
        assert manual['source'] == 'manual_test' and masked['output'] == '21' and masked['answer_match'] == 'correct'
        summaries = fetch(prefix + '/runs?view=summary')
        history = fetch(prefix + '/runs')
        private_values = (KEY, 'fixture-header-private', *PRIVATE)
        for record in (manual, quality, history, summaries):
            encoded = json.dumps(record)
            assert not any(marker in encoded for marker in ('resp_demo', 'msg_demo', *private_values))
        # Check the isolated store too; hiding a value only on GET is too late.
        store = (self.root / 'data/quality.db').read_bytes()
        assert all(value.encode() not in store for value in private_values)

        refs, routes, report = [], [], []
        for case, sample, run_id, original in zip(
                ('missing_terminal', 'recovered_item', 'private_reasoning'), (missing, recovered, masked),
                (self.quality_id, self.quality_id, self.manual_id), RESPONSES):
            capture = sample['response_capture']
            assert (capture['source'], capture['format'], capture['http_status']) == ('provider', 'sse', 200)
            assert capture['received_bytes'] == len(original.encode()) and not capture.get('truncated')
            assert not capture.get('read_incomplete') and not capture.get('unavailable')
            ref = capture['id']
            assert ref and ref not in refs
            refs.append(ref)
            route = path(run_id, ref)
            routes.append(route)
            status, raw, headers = get(route, True, headers=True)
            assert status == 200 and headers.get('Cache-Control') == 'no-store'
            detail = json.loads(raw)
            assert detail['run_id'] == run_id and detail['capture'] == capture
            body = detail['body']
            assert len(body.encode()) == capture['stored_bytes']
            assert all(value not in body for value in private_values)
            if case == 'private_reasoning':
                assert capture['redacted'] and 'response.completed' in body and '21' in body
            else:
                assert body == original and not capture.get('redacted'), case
            report.append({'case': case, 'status': sample['execution_status'], 'verdict': sample['quality_verdict'],
                           'stored_bytes': capture['stored_bytes'], 'received_bytes': capture['received_bytes'],
                           'redacted': bool(capture.get('redacted')), 'exact_match': body == original,
                           'stored_sha256': hashlib.sha256(body.encode()).hexdigest()})
        if phase == 'load':
            self.refs = refs
            assert get(routes[0])[0] == 401
            assert get(routes[0].replace('/v0/management/', '/v0/resource/'))[0] == 404
            assert get(path(self.manual_id, refs[0]), True)[0] == 404
            assert get(path(self.quality_id, refs[2]), True)[0] == 404
            assert get(path(self.quality_id, 'invalid'), True)[0] == 400
        else:
            assert refs == self.refs
            assert request('/runs/history', method='DELETE')['deleted'] == 1
            assert get(routes[2], True)[0] == 404 and get(routes[0], True)[0] == 200
            assert request('/rules/run-history', method='DELETE')['deleted'] == 1
            assert all(get(route, True)[0] == 404 for route in routes[:2])
        assert self.calls.read_bytes() == b'+++'
        assert not any((self.root / p).exists() for p in ('config-writes.jsonl', 'credential-access.jsonl'))
        return {'responses': report, 'upstream_calls': 3, 'config_writes': 0, 'ordinary_records_body_free': True,
                'sensitive_values_absent_from_store': True, 'authorization_checked': True,
                'cross_run_read_rejected': True, 'restored_and_cleared': phase == 'restart'}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--serve', action='store_true', help=argparse.SUPPRESS)
    parser.add_argument('--package', type=Path)
    parser.add_argument('--output', type=Path)
    args = parser.parse_args()
    if args.serve:
        audit = ThreadingHTTPServer(('127.0.0.1', 18888), AuditManagement)
        threading.Thread(target=audit.serve_forever, daemon=True).start()
        ThreadingHTTPServer(('127.0.0.1', 18887), CaptureUpstream).serve_forever()
    else:
        from smoke_ui_package import check
        if not (args.package and args.output):
            parser.error('specify --package and --output')
        check(args.package, args.output, provider_targets=True, provider_fixture=CaptureFixture)
